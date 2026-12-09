package service

import (
	"testing"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
)

// 这一组守的是 P0 里的「收钱不开货 / 一笔钱开两次」：
//   - 订单号解析：回调里是 "xxui-13"，直接 Atoi 必失败
//   - 可开通状态：pending 之外，review（买家催过单）与 expired（超时）也必须能补开
//   - 抢占：同一笔订单只能有一个执行体把它从可开通状态拿走

func TestParseShopOrderID(t *testing.T) {
	ok := map[string]int{
		"xxui-13":      13,
		"13":           13,
		"  xxui-7  ":   7,
		"xxui-1024":    1024,
		"202611290001": 202611290001,
	}
	for raw, want := range ok {
		got, err := ParseShopOrderID(raw)
		if err != nil {
			t.Fatalf("%q 应该能解析，却报错：%v", raw, err)
		}
		if got != want {
			t.Fatalf("%q 解析成 %d，期望 %d", raw, got, want)
		}
	}

	for _, bad := range []string{"", "   ", "xxui-", "xxui-abc", "xxui-0", "-5"} {
		if got, err := ParseShopOrderID(bad); err == nil {
			t.Fatalf("%q 不该解析成功，却得到 %d", bad, got)
		}
	}
}

func TestCanClaimOrder(t *testing.T) {
	for _, s := range []string{orderPending, orderReview, orderExpired} {
		if !CanClaimOrder(s) {
			t.Fatalf("%s 是应该能开通的状态，却被拒绝", s)
		}
	}
	for _, s := range []string{orderApproved, orderRejected, orderApproving, "", "unknown"} {
		if CanClaimOrder(s) {
			t.Fatalf("%s 不该被当成可开通状态", s)
		}
	}
}

// TestOrderClaimOnlyOnce 直接验抢占语句的语义：两个执行体同时抢，只有一个拿到。
// 这是「同一笔钱叠加两次流量」的根因所在——没有这条条件 UPDATE 时，
// 回调线程与 20 秒对账轮询会双双通过状态判断，各开一次。
func TestOrderClaimOnlyOnce(t *testing.T) {
	setupTrafficResetDB(t)

	order := &model.Order{
		ChatId: 10001,
		Status: orderPending,
		PlanGb: 100,
		Days:   30,
		Price:  20.00,
	}
	if err := database.GetDB().Create(order).Error; err != nil {
		t.Fatalf("create order: %v", err)
	}

	claim := func() int64 {
		res := database.GetDB().Model(&model.Order{}).
			Where("id = ? AND status IN ?", order.Id, claimableStatuses).
			Update("status", orderApproving)
		if res.Error != nil {
			t.Fatalf("claim: %v", res.Error)
		}
		return res.RowsAffected
	}

	if n := claim(); n != 1 {
		t.Fatalf("第一次抢占应该成功，RowsAffected=%d", n)
	}
	if n := claim(); n != 0 {
		t.Fatalf("第二次抢占必须失败，RowsAffected=%d（会导致同一笔钱开两次）", n)
	}

	latest, err := (&ShopService{}).GetOrder(order.Id)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if latest.Status != orderApproving {
		t.Fatalf("状态应为 %s，实际 %s", orderApproving, latest.Status)
	}
}

// TestClientHasOrderTag 守的是「同一单只叠加一次」：补偿重试与重复回调都会走
// extendExistingClient，没有这道去重就会白送一倍额度。
func TestClientHasOrderTag(t *testing.T) {
	cases := []struct {
		comment string
		orderId int
		want    bool
	}{
		{shopClientComment(7, "", 1001), 7, true},   // 本单标记
		{shopClientComment(7, "@abc", 1001), 7, true},
		{shopClientComment(77, "", 1001), 7, false}, // #77 不能被 #7 命中
		{shopClientComment(17, "", 1001), 7, false},
		{"", 7, false},
		{"手工备注", 7, false},
		{shopClientComment(7, "", 1001), 0, false}, // orderId<=0 不参与判重
		{"老的 bot订单#7 备注再买一单#12", 12, true},
	}
	for i, c := range cases {
		if got := clientHasOrderTag(c.comment, c.orderId); got != c.want {
			t.Fatalf("case %d：clientHasOrderTag(%q, %d) = %v，期望 %v", i, c.comment, c.orderId, got, c.want)
		}
	}
}
