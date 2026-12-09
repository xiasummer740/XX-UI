package service

import (
	"testing"
	"time"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
)

// 守 P0：approving 是只进不出的状态。抢占成功后进程被重启/panic 带走时
// rollback 不会执行，订单永久卡住；那时开通/驳回/撤销三条人工出路全断。
// 对账任务每 20 秒调一次 recoverStuckApproving 把它捞回来。
func TestRecoverStuckApproving(t *testing.T) {
	setupTrafficResetDB(t)

	mk := func(chatId int64, status string, handledAt int64) *model.Order {
		o := &model.Order{ChatId: chatId, Status: status, HandledAt: handledAt, PlanGb: 10, Days: 30, Price: 5}
		if err := database.GetDB().Create(o).Error; err != nil {
			t.Fatalf("create order: %v", err)
		}
		return o
	}

	stuck := mk(1001, orderApproving, time.Now().Add(-10*time.Minute).Unix()) // 该回收
	fresh := mk(1002, orderApproving, time.Now().Unix())                      // 正在开通，别动
	pending := mk(1003, orderPending, 0)                                      // 无关，别动
	approved := mk(1004, orderApproved, time.Now().Add(-time.Hour).Unix())    // 已完成，别动

	n := (&ShopService{}).recoverStuckApproving(5 * time.Minute)
	if n != 1 {
		t.Fatalf("应只回收 1 笔，实际 %d", n)
	}

	svc := &ShopService{}
	check := func(o *model.Order, want, why string) {
		got, err := svc.GetOrder(o.Id)
		if err != nil {
			t.Fatalf("GetOrder(%d): %v", o.Id, err)
		}
		if got.Status != want {
			t.Fatalf("%s：订单 #%d 状态应为 %s，实际 %s", why, o.Id, want, got.Status)
		}
	}
	check(stuck, orderPending, "卡死 10 分钟的单要放回待确认")
	check(fresh, orderApproving, "刚开始开通的单不能被抢走")
	check(pending, orderPending, "本来就在待确认的单不受影响")
	check(approved, orderApproved, "已开通的单不能被降级")
}
