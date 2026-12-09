package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// seedProbeState 把一份状态直接写进探针状态文件，绕开上报判定，
// 只测「该不该推 TG」这一层。
func seedProbeState(t *testing.T, st *VPSProbeState) {
	t.Helper()
	bs, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("XUI_DB_FOLDER"), "vpsprobe.json"), bs, 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}
}

// 30 秒的部分不通属于跨境链路抖动，不该吵醒老板。
func TestTakeVPSProbeAlert_PartialShortBlipIsSilent(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	now := time.Now().Unix()
	seedProbeState(t, &VPSProbeState{
		Status: VPSProbePartial, PrevStatus: VPSProbeOK,
		Since: now - 30, LastAt: now,
	})
	if _, ok := TakeVPSProbeAlert(180); ok {
		t.Fatal("持续 30 秒的 partial 不应推送")
	}
}

// 持续超过阈值才推，且同一异常只推一次。
func TestTakeVPSProbeAlert_PartialSustainedPushesOnce(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	now := time.Now().Unix()
	seedProbeState(t, &VPSProbeState{
		Status: VPSProbePartial, PrevStatus: VPSProbeOK,
		Since: now - 200, LastAt: now,
		OpenPorts: 2, TotalPorts: 3,
	})

	ev, ok := TakeVPSProbeAlert(180)
	if !ok {
		t.Fatal("持续 200 秒的 partial 应当推送")
	}
	if ev.To != VPSProbePartial || ev.From != VPSProbeOK {
		t.Fatalf("事件不对：%+v", ev)
	}
	if ev.Note == "" {
		t.Fatal("明细不该为空")
	}

	if _, again := TakeVPSProbeAlert(180); again {
		t.Fatal("同一 partial 不应重复推送")
	}
}

// 没推过告警的 ok 是常态，不该推「已恢复」。
func TestTakeVPSProbeAlert_OKWithoutPriorAlertIsSilent(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	now := time.Now().Unix()
	seedProbeState(t, &VPSProbeState{
		Status: VPSProbeOK, PrevStatus: VPSProbeOK,
		Since: now, LastAt: now, OpenPorts: 3, TotalPorts: 3,
	})
	if _, ok := TakeVPSProbeAlert(180); ok {
		t.Fatal("没推过告警就不该推恢复")
	}
}

// 推过 partial 之后再恢复，才推「已恢复」，且只推一次。
func TestTakeVPSProbeAlert_RecoverAfterAlertPushesOnce(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	now := time.Now().Unix()
	seedProbeState(t, &VPSProbeState{
		Status: VPSProbeOK, PrevStatus: VPSProbePartial,
		Since: now, LastAt: now,
		OpenPorts: 3, TotalPorts: 3,
		Alerted: VPSProbePartial, AlertedAt: now - 120,
	})

	ev, ok := TakeVPSProbeAlert(180)
	if !ok {
		t.Fatal("告警后的恢复应当推送")
	}
	if ev.To != VPSProbeOK || ev.From != VPSProbePartial {
		t.Fatalf("恢复事件不对：%+v", ev)
	}
	if _, again := TakeVPSProbeAlert(180); again {
		t.Fatal("恢复不应重复推送")
	}
}

// 全端口不通是真故障，不设时长闸，立即推。
func TestTakeVPSProbeAlert_BlockedIsImmediate(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	now := time.Now().Unix()
	seedProbeState(t, &VPSProbeState{
		Status: VPSProbeBlocked, PrevStatus: VPSProbeOK,
		Since: now - 5, LastAt: now,
	})
	ev, ok := TakeVPSProbeAlert(180)
	if !ok {
		t.Fatal("blocked 应立即推送")
	}
	if ev.To != VPSProbeBlocked {
		t.Fatalf("事件不对：%+v", ev)
	}
}

// partial 升级成 blocked 要推（比 partial 严重），blocked 落回 partial 不重复推。
func TestTakeVPSProbeAlert_UpgradePartialToBlocked(t *testing.T) {
	t.Setenv("XUI_DB_FOLDER", t.TempDir())
	now := time.Now().Unix()
	seedProbeState(t, &VPSProbeState{
		Status: VPSProbeBlocked, PrevStatus: VPSProbePartial,
		Since: now - 5, LastAt: now,
		Alerted: VPSProbePartial, AlertedAt: now - 300,
	})
	if ev, ok := TakeVPSProbeAlert(180); !ok || ev.To != VPSProbeBlocked {
		t.Fatalf("partial→blocked 应推送，得到 ok=%v ev=%+v", ok, ev)
	}

	seedProbeState(t, &VPSProbeState{
		Status: VPSProbePartial, PrevStatus: VPSProbeBlocked,
		Since: now - 400, LastAt: now,
		Alerted: VPSProbeBlocked, AlertedAt: now - 300,
	})
	if _, ok := TakeVPSProbeAlert(180); ok {
		t.Fatal("已有告警在生效时，blocked→partial 不应再推一条")
	}
}

// 失败原因要翻成人话，未知码原样保留。
func TestErrLabel(t *testing.T) {
	cases := map[string]string{
		"":            "",
		"unreachable": "不可达",
		"timeout":     "超时",
		"refused":     "连接被拒",
		"egress":      "出口IP不符",
		"exit28":      "curl退出码28",
		"weird":       "weird",
	}
	for in, want := range cases {
		if got := errLabel(in); got != want {
			t.Fatalf("errLabel(%q) = %q, want %q", in, got, want)
		}
	}
}
