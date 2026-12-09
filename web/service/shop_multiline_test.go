package service

import (
	"testing"

	"github.com/XiaSummer740/XX-UI/database/model"
)

// TestShopClientBaseEmail 验证多线路 email 后缀（-N）剥离逻辑。
func TestShopClientBaseEmail(t *testing.T) {
	cases := map[string]string{
		"tg100":       "tg100",
		"tg100-2":     "tg100",
		"tg100-3":     "tg100",
		"tg100-10":    "tg100",
		"tg100-x":     "tg100-x",     // 后缀非纯数字，不剥离
		"tg-100123":   "tg-100123",   // 负 chatId 无后缀，原样返回
		"tg-100123-2": "tg-100123",   // 负 chatId 带后缀，剥后缀
		"tg-100123-x": "tg-100123-x", // 负 chatId 后缀非纯数字，原样返回
		"alice":       "alice",
		"":            "",
	}
	for in, want := range cases {
		if got := shopClientBaseEmail(in); got != want {
			t.Fatalf("shopClientBaseEmail(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestChatIdFromEmailMultiline 验证 tg<chatId>-N 形式的 email 能正确还原 chatId。
func TestChatIdFromEmailMultiline(t *testing.T) {
	if got := chatIdFromEmail("tg123"); got != 123 {
		t.Fatalf("chatIdFromEmail(tg123) = %d, want 123", got)
	}
	if got := chatIdFromEmail("tg123-2"); got != 123 {
		t.Fatalf("chatIdFromEmail(tg123-2) = %d, want 123", got)
	}
	if got := chatIdFromEmail("tg123-10"); got != 123 {
		t.Fatalf("chatIdFromEmail(tg123-10) = %d, want 123", got)
	}
	if got := chatIdFromEmail("alice"); got != 0 {
		t.Fatalf("chatIdFromEmail(alice) = %d, want 0", got)
	}
	if got := chatIdFromEmail("tg-100123"); got != -100123 {
		t.Fatalf("chatIdFromEmail(tg-100123) = %d, want -100123", got)
	}
	if got := chatIdFromEmail("tg-100123-2"); got != -100123 {
		t.Fatalf("chatIdFromEmail(tg-100123-2) = %d, want -100123", got)
	}
}

// TestBuildShopClientSharedSubId 验证多条 client 复用同一 subId、email 与 totalGB 落字段正确。
func TestBuildShopClientSharedSubId(t *testing.T) {
	subId := "0123456789abcdef"
	emails := []string{"tg100", "tg100-2", "tg100-3"}
	const perLine = int64(100) * 1024 * 1024 * 1024 / 3
	for _, email := range emails {
		c := buildShopClient(model.VLESS, email, perLine, 30, 100, 1, 2, "fe(@fey)", subId)
		if c["subId"] != subId {
			t.Fatalf("client %s subId = %v, want %s", email, c["subId"], subId)
		}
		if c["email"] != email {
			t.Fatalf("client email = %v, want %s", c["email"], email)
		}
		if c["totalGB"] != perLine {
			t.Fatalf("client %s totalGB = %v, want %d", email, c["totalGB"], perLine)
		}
		if c["tgId"] != int64(100) {
			t.Fatalf("client %s tgId = %v, want 100", email, c["tgId"])
		}
	}
}

// gbBytes 把 GB 换算成字节，便于测试里写可读的流量值。
func gbBytes(v int64) int64 { return v * bytesPerGB }

// TestPerLineBytes 覆盖修复 1 的均分核心：续费总叠加量恒等于本单 gb、每条得 gb/len(refs)。
func TestPerLineBytes(t *testing.T) {
	const gb = 100

	// 存量单线路用户（refs=1）续费拿到完整 gb
	if got := perLineBytes(gb, 1); got != gbBytes(gb) {
		t.Fatalf("perLineBytes(%d, 1) = %d, want %d", gb, got, gbBytes(gb))
	}

	// 多线路（refs=3）每条得 gb/3；总叠加量不超本单 gb，且舍入损失 < n 字节
	const n = 3
	perLine := perLineBytes(gb, n)
	if want := gbBytes(gb) / int64(n); perLine != want {
		t.Fatalf("perLineBytes(%d, %d) = %d, want %d", gb, n, perLine, want)
	}
	total := perLine * int64(n)
	if total > gbBytes(gb) || gbBytes(gb)-total >= int64(n) {
		t.Fatalf("总叠加量 %d 偏离本单 %d 超过整数除法的舍入范围", total, gbBytes(gb))
	}

	// 整除场景（refs=4）总叠加量严格等于本单 gb
	perLine4 := perLineBytes(gb, 4)
	if perLine4*4 != gbBytes(gb) {
		t.Fatalf("refs=4 总叠加量 %d != 本单 %d", perLine4*4, gbBytes(gb))
	}
}

// TestRevokeLineTotal 覆盖修复 2 的扣回核心：per-line 精确扣回、不超扣历史额度、避 0。
func TestRevokeLineTotal(t *testing.T) {
	// 正常扣回：300GB 扣回本单 100GB，剩 200GB，已用 50GB，历史额度保留
	if got := revokeLineTotal(gbBytes(300), gbBytes(100), gbBytes(50)); got != gbBytes(200) {
		t.Fatalf("revokeLineTotal(300,100,50) = %d, want %d", got, gbBytes(200))
	}
	// 未超扣历史额度：扣完会低于已用量时压到已用量
	if got := revokeLineTotal(gbBytes(300), gbBytes(100), gbBytes(250)); got != gbBytes(250) {
		t.Fatalf("revokeLineTotal(300,100,250) = %d, want %d（压到已用量）", got, gbBytes(250))
	}
	// 扣到负数 clamp 0；used=0 时最低给 1 字节（0 表示不限流量）
	if got := revokeLineTotal(gbBytes(50), gbBytes(100), 0); got != 1 {
		t.Fatalf("revokeLineTotal(50,100,0) = %d, want 1", got)
	}
	// used=0 正常扣回
	if got := revokeLineTotal(gbBytes(200), gbBytes(100), 0); got != gbBytes(100) {
		t.Fatalf("revokeLineTotal(200,100,0) = %d, want %d", got, gbBytes(100))
	}
}

// TestRevokeLineExpiry 覆盖修复 2 的到期扣回：往前扣 days 天，最多扣到 nowMs。
func TestRevokeLineExpiry(t *testing.T) {
	const nowMs = int64(1000)
	if got := revokeLineExpiry(nowMs+10*msPerDay, 3, nowMs); got != nowMs+7*msPerDay {
		t.Fatalf("revokeLineExpiry = %d, want %d", got, nowMs+7*msPerDay)
	}
	if got := revokeLineExpiry(nowMs+msPerDay, 3, nowMs); got != nowMs {
		t.Fatalf("revokeLineExpiry = %d, want %d（立刻到期）", got, nowMs)
	}
}

// TestRevokeShouldDisable 覆盖「扣净才 disable」：扣到已用量或到期才停用，剩余额度则不停用。
func TestRevokeShouldDisable(t *testing.T) {
	const nowMs = int64(1000)
	future := nowMs + msPerDay
	// 扣净（newTotal == used）→ 停用
	if !revokeShouldDisable(gbBytes(100), gbBytes(100), future, nowMs) {
		t.Fatal("扣净应停用")
	}
	// 还剩额度且未到期 → 不停用
	if revokeShouldDisable(gbBytes(200), gbBytes(100), future, nowMs) {
		t.Fatal("还剩额度不应停用")
	}
	// 已到期 → 停用
	if !revokeShouldDisable(gbBytes(200), gbBytes(100), nowMs, nowMs) {
		t.Fatal("已到期应停用")
	}
}
