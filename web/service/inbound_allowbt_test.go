package service

import (
	"encoding/json"
	"testing"

	"github.com/XiaSummer740/XX-UI/database/model"
	"github.com/XiaSummer740/XX-UI/xray"
)

// withFakeXrayProcess 让包级 p 不为 nil。
// UpdateInboundClient 末尾会调 s.xrayApi.Init(p.GetAPIPort()) 踢掉旧连接；
// 测试环境没有 xray 进程，p 为 nil 会直接 panic。给它一个 apiPort=0 的假进程，
// Init(0) 连接失败后走 needRestart 分支，不影响 settings 的读写断言。
func withFakeXrayProcess(t *testing.T) {
	t.Helper()
	prev := p
	p = xray.NewProcess(&xray.Config{})
	t.Cleanup(func() { p = prev })
}

// 这一组测试守的是 P1-1 的另一半：前端（inbound.js）现在会带 allowBt 过来，
// 后端必须能接住并且写回 settings。曾经前端三处模型都没有 allowBt，
// 于是每次保存客户端都会走到 delete 分支，把入站里已有的 BT 白名单静默抹掉。
//
// 不用整个 UpdateInboundClient 跑 DB：那条路径末尾会 Init xray API 并移除用户，
// 测试环境没有 xray 进程（web/service/xray.go:430 的包级 p 为 nil），会 panic。
// 所以这里分别测两端：解析（struct tag）与回写（applyClientExtraFields）。

const (
	testAllowBtEmail = "whitelisted@test"
	testAllowBtUUID  = "11111111-2222-3333-4444-555555555555"
)

// singleClientSettings 造一份前端 toJson() 会产出的「单客户端」settings JSON。
func singleClientSettings(allowBt bool) string {
	client := map[string]any{
		"id":         testAllowBtUUID,
		"email":      testAllowBtEmail,
		"enable":     true,
		"flow":       "",
		"limitIp":    0,
		"totalGB":    0,
		"expiryTime": 0,
		"tgId":       "",
		"subId":      "abcdefghijklmnop",
		"comment":    "",
		"reset":      0,
	}
	// 关键：只有 true 才写进 JSON —— 和前端 _clientBaseToJson() 的 allowBt === true 一致。
	if allowBt {
		client["allowBt"] = true
	}
	b, _ := json.Marshal(map[string]any{"clients": []any{client}})
	return string(b)
}

// TestGetClientsReadsAllowBt 确认 struct tag 能把前端的 allowBt 解析进 model.Client。
func TestGetClientsReadsAllowBt(t *testing.T) {
	svc := &InboundService{}
	for _, want := range []bool{true, false} {
		inbound := &model.Inbound{Protocol: "vless", Settings: singleClientSettings(want)}
		clients, err := svc.GetClients(inbound)
		if err != nil {
			t.Fatalf("GetClients: %v", err)
		}
		if len(clients) != 1 {
			t.Fatalf("want 1 client, got %d", len(clients))
		}
		if clients[0].AllowBt != want {
			t.Fatalf("AllowBt 解析错了：want %v, got %v（model.Client 的 json tag 是否还能接住 allowBt？）", want, clients[0].AllowBt)
		}
	}
}

// TestApplyClientExtraFieldsAllowBt 是「保存客户端不会抹掉白名单」的核心回归测试。
func TestApplyClientExtraFieldsAllowBt(t *testing.T) {
	// 场景一：原本开着白名单，编辑其他字段后提交 —— allowBt 必须保留。
	existing := map[string]any{"email": testAllowBtEmail, "allowBt": true}
	applyClientExtraFields(existing, model.Client{Email: testAllowBtEmail, AllowBt: true})
	if v, ok := existing["allowBt"]; !ok || v != true {
		t.Fatalf("开着白名单的客户端保存后丢了 allowBt：%v (存在=%v)", v, ok)
	}

	// 场景二：用户主动关掉 —— 字段必须删除，而不是留下 allowBt:false。
	existing = map[string]any{"email": testAllowBtEmail, "allowBt": true}
	applyClientExtraFields(existing, model.Client{Email: testAllowBtEmail, AllowBt: false})
	if v, ok := existing["allowBt"]; ok {
		t.Fatalf("关掉白名单后字段仍残留：allowBt=%v", v)
	}

	// 场景三：老数据里没有这个 key，开着白名单要能补上。
	fresh := map[string]any{"email": testAllowBtEmail}
	applyClientExtraFields(fresh, model.Client{Email: testAllowBtEmail, AllowBt: true})
	if v, ok := fresh["allowBt"]; !ok || v != true {
		t.Fatalf("新开白名单没写进去：%v (存在=%v)", v, ok)
	}

	// 场景四：speedLimit 一起验，避免重构共用函数时把老字段弄坏。
	sl := map[string]any{"email": testAllowBtEmail, "speedLimit": 100}
	applyClientExtraFields(sl, model.Client{Email: testAllowBtEmail, SpeedLimit: 0})
	if _, ok := sl["speedLimit"]; ok {
		t.Fatal("speedLimit 归零后应删除字段")
	}
	applyClientExtraFields(sl, model.Client{Email: testAllowBtEmail, SpeedLimit: 50})
	if v, ok := sl["speedLimit"]; !ok || v != float64(50) {
		if v2, ok2 := sl["speedLimit"]; !ok2 || v2 != 50 {
			t.Fatalf("speedLimit 没写回去：%v (存在=%v)", v2, ok2)
		}
	}
}
