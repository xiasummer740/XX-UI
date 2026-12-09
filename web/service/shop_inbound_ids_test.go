package service

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XiaSummer740/XX-UI/web/entity"
	"github.com/gin-gonic/gin"
)

// 这一组守的是 P1-2：多线路投放的配置一直「只读不写」——
// GetShopInboundIDs() 会读 shopInboundIds，但没有任何入口能把它写进去，
// 于是 shopEnable 之后的所有多线路代码都只在 i==0 上跑，等于白写。

// TestShopInboundIdsBoundFromForm 验证设置页提交时能被 Gin 绑进 []int。
// 前端 axios-init.js 用 Qs.stringify(..., {arrayFormat:'repeat'})，
// 所以请求体是 shopInboundIds=3&shopInboundIds=5。
func TestShopInboundIdsBoundFromForm(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var bound *entity.AllSetting
	r := gin.New()
	r.POST("/x", func(c *gin.Context) {
		s := &entity.AllSetting{}
		if err := c.ShouldBind(s); err != nil {
			t.Fatalf("ShouldBind: %v", err)
		}
		bound = s
		c.Status(200)
	})

	body := "shopInboundIds=3&shopInboundIds=5&shopInboundId=0&shopDailyLimit=3"
	req := httptest.NewRequest("POST", "/x", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.ServeHTTP(httptest.NewRecorder(), req)

	if bound == nil {
		t.Fatal("handler 没有执行")
	}
	if len(bound.ShopInboundIds) != 2 || bound.ShopInboundIds[0] != 3 || bound.ShopInboundIds[1] != 5 {
		t.Fatalf("多选入站绑定失败：%v（前端 arrayFormat=repeat，这里必须绑成 [3 5]）", bound.ShopInboundIds)
	}
}

// TestShopInboundIdsRoundTrip 走真实反射链路：写设置 → 读设置 → 取投放列表。
func TestShopInboundIdsRoundTrip(t *testing.T) {
	setupTrafficResetDB(t)

	ss := &SettingService{}
	// 写入侧：UpdateAllSetting 要把它落成 JSON 数组，而不是 Go 的 "[3 5]"。
	if err := ss.UpdateAllSetting(&entity.AllSetting{ShopInboundIds: []int{3, 5}, ShopInboundId: 0}, "shopInboundIds"); err != nil {
		t.Fatalf("UpdateAllSetting: %v", err)
	}

	stored, err := ss.getString(shopInboundIdsKey)
	if err != nil {
		t.Fatalf("getString(%s): %v", shopInboundIdsKey, err)
	}
	if stored != "[3,5]" {
		t.Fatalf("落库格式应为 JSON 数组 [3,5]，实际 %q", stored)
	}

	// 读取侧：GetAllSetting 要把字符串还原成 []int，否则设置页拿不到勾选状态。
	all, err := ss.GetAllSetting()
	if err != nil {
		t.Fatalf("GetAllSetting: %v", err)
	}
	if len(all.ShopInboundIds) != 2 || all.ShopInboundIds[0] != 3 || all.ShopInboundIds[1] != 5 {
		t.Fatalf("回填的 shopInboundIds 不对：%v", all.ShopInboundIds)
	}

	// 消费侧：开通订单时读的就是这个列表。
	ids := (&ShopService{}).GetShopInboundIDs()
	if len(ids) != 2 || ids[0] != 3 || ids[1] != 5 {
		t.Fatalf("GetShopInboundIDs 返回 %v，期望 [3 5]", ids)
	}

	// 多线路清空后要回退到旧的单入站配置，不能变成「一个都没有」。
	if err := ss.UpdateAllSetting(&entity.AllSetting{ShopInboundIds: []int{}, ShopInboundId: 7}, "shopInboundIds", "shopInboundId"); err != nil {
		t.Fatalf("UpdateAllSetting(clear): %v", err)
	}
	ids = (&ShopService{}).GetShopInboundIDs()
	if len(ids) != 1 || ids[0] != 7 {
		t.Fatalf("清空多线路后应回退到旧配置 7，实际 %v", ids)
	}
}
