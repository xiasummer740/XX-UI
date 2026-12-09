package service

import (
	"encoding/json"
	"testing"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
)

// 真实入口回归：走 UpdateInboundClient（客户端编辑表单的后端路径）跑一次 DB，
// 证明「带 allowBt 提交 → 库里留下 allowBt」「不带 allowBt 提交 → 被删除」。
func TestUpdateInboundClientKeepsAllowBt(t *testing.T) {
	setupTrafficResetDB(t)
	withFakeXrayProcess(t)

	inbound := &model.Inbound{
		UserId:         1,
		Remark:         "allowbt-regression",
		Enable:         true,
		Port:           28801,
		Protocol:       "vless",
		Settings:       singleClientSettings(true),
		StreamSettings: `{"network":"tcp","security":"none"}`,
		Sniffing:       `{"enabled":false}`,
		Tag:            "inbound-28801",
	}
	if err := database.GetDB().Create(inbound).Error; err != nil {
		t.Fatalf("insert inbound: %v", err)
	}

	svc := &InboundService{}
	// 第一步：编辑一个已经开了白名单的客户端，白名单必须还在。
	if _, err := svc.UpdateInboundClient(&model.Inbound{
		Id:             inbound.Id,
		Protocol:       "vless",
		Port:           inbound.Port,
		Settings:       singleClientSettings(true),
		StreamSettings: inbound.StreamSettings,
		Sniffing:       inbound.Sniffing,
	}, testAllowBtUUID); err != nil {
		t.Fatalf("UpdateInboundClient(keep): %v", err)
	}

	got, err := svc.GetInbound(inbound.Id)
	if err != nil {
		t.Fatalf("GetInbound: %v", err)
	}
	var settings struct {
		Clients []map[string]any `json:"clients"`
	}
	if err := json.Unmarshal([]byte(got.Settings), &settings); err != nil {
		t.Fatalf("unmarshal: %v raw=%s", err, got.Settings)
	}
	if len(settings.Clients) != 1 {
		t.Fatalf("want 1 client, got %d", len(settings.Clients))
	}
	if v, ok := settings.Clients[0]["allowBt"]; !ok || v != true {
		t.Fatalf("编辑后白名单丢了：allowBt=%v (存在=%v) raw=%s", v, ok, got.Settings)
	}

	// 第二步：真正关掉，字段应被删除（而不是留下 allowBt:false）。
	if _, err := svc.UpdateInboundClient(&model.Inbound{
		Id:             inbound.Id,
		Protocol:       "vless",
		Port:           inbound.Port,
		Settings:       singleClientSettings(false),
		StreamSettings: inbound.StreamSettings,
		Sniffing:       inbound.Sniffing,
	}, testAllowBtUUID); err != nil {
		t.Fatalf("UpdateInboundClient(clear): %v", err)
	}
	got, err = svc.GetInbound(inbound.Id)
	if err != nil {
		t.Fatalf("GetInbound(2): %v", err)
	}
	settings.Clients = nil
	if err := json.Unmarshal([]byte(got.Settings), &settings); err != nil {
		t.Fatalf("unmarshal(2): %v", err)
	}
	if v, ok := settings.Clients[0]["allowBt"]; ok {
		t.Fatalf("关掉白名单后字段仍存在：allowBt=%v", v)
	}
}
