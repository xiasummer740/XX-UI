// Package service provides business logic services for the XX-UI web panel,
// including inbound/outbound management, user administration, settings, and Xray integration.
package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
	"github.com/XiaSummer740/XX-UI/logger"
	"github.com/XiaSummer740/XX-UI/util/common"
	"github.com/XiaSummer740/XX-UI/xray"
	"github.com/google/uuid"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// InboundService provides business logic for managing Xray inbound configurations.
// It handles CRUD operations for inbounds, client management, traffic monitoring,
// and integration with the Xray API for real-time updates.
type InboundService struct {
	xrayApi xray.XrayAPI
}

type CopyClientsResult struct {
	Added   []string `json:"added"`
	Skipped []string `json:"skipped"`
	Errors  []string `json:"errors"`
}

// GetInbounds retrieves all inbounds for a specific user.
// Returns a slice of inbound models with their associated client statistics.
func (s *InboundService) GetInbounds(userId int) ([]*model.Inbound, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).Preload("ClientStats").Where("user_id = ?", userId).Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	// Enrich client stats with UUID/SubId from inbound settings
	for _, inbound := range inbounds {
		clients, _ := s.GetClients(inbound)
		if len(clients) == 0 || len(inbound.ClientStats) == 0 {
			continue
		}
		// Build a map email -> client
		cMap := make(map[string]model.Client, len(clients))
		for _, c := range clients {
			cMap[strings.ToLower(c.Email)] = c
		}
		for i := range inbound.ClientStats {
			email := strings.ToLower(inbound.ClientStats[i].Email)
			if c, ok := cMap[email]; ok {
				inbound.ClientStats[i].UUID = c.ID
				inbound.ClientStats[i].SubId = c.SubID
			}
		}
	}
	return inbounds, nil
}

// GetAllInbounds retrieves all inbounds from the database.
// Returns a slice of all inbound models with their associated client statistics.
func (s *InboundService) GetAllInbounds() ([]*model.Inbound, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).Preload("ClientStats").Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	// Enrich client stats with UUID/SubId from inbound settings
	for _, inbound := range inbounds {
		clients, _ := s.GetClients(inbound)
		if len(clients) == 0 || len(inbound.ClientStats) == 0 {
			continue
		}
		cMap := make(map[string]model.Client, len(clients))
		for _, c := range clients {
			cMap[strings.ToLower(c.Email)] = c
		}
		for i := range inbound.ClientStats {
			email := strings.ToLower(inbound.ClientStats[i].Email)
			if c, ok := cMap[email]; ok {
				inbound.ClientStats[i].UUID = c.ID
				inbound.ClientStats[i].SubId = c.SubID
			}
		}
	}
	return inbounds, nil
}

func (s *InboundService) GetInboundsByTrafficReset(period string) ([]*model.Inbound, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).Where("traffic_reset = ?", period).Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	return inbounds, nil
}

func (s *InboundService) checkPortExist(listen string, port int, ignoreId int) (bool, error) {
	db := database.GetDB()
	if listen == "" || listen == "0.0.0.0" || listen == "::" || listen == "::0" {
		db = db.Model(model.Inbound{}).Where("port = ?", port)
	} else {
		db = db.Model(model.Inbound{}).
			Where("port = ?", port).
			Where(
				db.Model(model.Inbound{}).Where(
					"listen = ?", listen,
				).Or(
					"listen = \"\"",
				).Or(
					"listen = \"0.0.0.0\"",
				).Or(
					"listen = \"::\"",
				).Or(
					"listen = \"::0\""))
	}
	if ignoreId > 0 {
		db = db.Where("id != ?", ignoreId)
	}
	var count int64
	err := db.Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (s *InboundService) GetClients(inbound *model.Inbound) ([]model.Client, error) {
	var settings map[string]any
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		return nil, fmt.Errorf("failed to parse settings: %v", err)
	}
	if settings == nil {
		return nil, fmt.Errorf("setting is null")
	}

	rawClients, ok := settings["clients"]
	if !ok || rawClients == nil {
		return nil, nil
	}

	clientsArr, ok := rawClients.([]any)
	if !ok {
		return nil, fmt.Errorf("clients is not an array")
	}

	var result []model.Client
	for _, raw := range clientsArr {
		clientMap, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		// Fix: tgId can be an empty string "" in the database,
		// but model.Client.TgID is int64, which causes json.Unmarshal to fail.
		// Replace empty string tgId with 0 to allow successful parsing.
		if tgIdVal, exists := clientMap["tgId"]; exists {
			if strVal, ok := tgIdVal.(string); ok && strVal == "" {
				clientMap["tgId"] = 0
			}
		}
		bs, err := json.Marshal(clientMap)
		if err != nil {
			continue
		}
		var c model.Client
		if err := json.Unmarshal(bs, &c); err != nil {
			continue
		}
		result = append(result, c)
	}
	return result, nil
}

func (s *InboundService) getAllEmails() ([]string, error) {
	db := database.GetDB()
	var emails []string
	err := db.Raw(`
		SELECT JSON_EXTRACT(client.value, '$.email')
		FROM inbounds,
			JSON_EACH(JSON_EXTRACT(inbounds.settings, '$.clients')) AS client
		`).Scan(&emails).Error
	if err != nil {
		return nil, err
	}
	return emails, nil
}

func (s *InboundService) contains(slice []string, str string) bool {
	lowerStr := strings.ToLower(str)
	for _, s := range slice {
		if strings.ToLower(s) == lowerStr {
			return true
		}
	}
	return false
}

// applyClientExtraFields 把不属 Xray client schema 的扩展字段写回 settings 里的 client map。
//
// speedLimit / allowBt 是面板自己加的（见 database/model/model.go），Xray 不认这两个 key，
// 所以 GetClients 把它们解析成 struct 字段之后，保存时必须手动写回去，否则一存就丢。
// 关闭时用 delete 而不是留 false：老配置里残留的 true 会让人误判白名单状态。
func applyClientExtraFields(cm map[string]any, c model.Client) {
	if c.SpeedLimit > 0 {
		cm["speedLimit"] = c.SpeedLimit
	} else {
		delete(cm, "speedLimit")
	}
	if c.AllowBt {
		cm["allowBt"] = true
	} else {
		delete(cm, "allowBt")
	}
}

func (s *InboundService) checkEmailsExistForClients(clients []model.Client) (string, error) {
	allEmails, err := s.getAllEmails()
	if err != nil {
		return "", err
	}
	var emails []string
	for _, client := range clients {
		if client.Email != "" {
			if s.contains(emails, client.Email) {
				return client.Email, nil
			}
			if s.contains(allEmails, client.Email) {
				return client.Email, nil
			}
			emails = append(emails, client.Email)
		}
	}
	return "", nil
}

func (s *InboundService) checkEmailExistForInbound(inbound *model.Inbound) (string, error) {
	clients, err := s.GetClients(inbound)
	if err != nil {
		return "", err
	}
	allEmails, err := s.getAllEmails()
	if err != nil {
		return "", err
	}
	var emails []string
	for _, client := range clients {
		if client.Email != "" {
			if s.contains(emails, client.Email) {
				return client.Email, nil
			}
			if s.contains(allEmails, client.Email) {
				return client.Email, nil
			}
			emails = append(emails, client.Email)
		}
	}
	return "", nil
}

// AddInbound creates a new inbound configuration.
// It validates port uniqueness, client email uniqueness, and required fields,
// then saves the inbound to the database and optionally adds it to the running Xray instance.
// Returns the created inbound, whether Xray needs restart, and any error.
// defaultTrafficReset 读取「新建入站时默认使用的流量重置策略」。
// 这是全局配置（面板「VPS 配置」里的「流量重置日」），换 VPS 时改一次即可，
// 新建入站会自动继承，不必每个入站单独设定。
func defaultTrafficReset() (string, int) {
	method := "never"
	day := 1
	db := database.GetDB()

	var methodSetting model.Setting
	if err := db.Model(model.Setting{}).Where("`key` = ?", "defaultResetMethod").First(&methodSetting).Error; err == nil && methodSetting.Value != "" {
		method = methodSetting.Value
	}
	if !validResetMethods[method] {
		// 配置被写坏时宁可回落到 never 并留下告警，也不要把非法值继续传播给新入站
		logger.Warning("Invalid defaultResetMethod in settings, falling back to \"never\":", method)
		method = "never"
	}
	var daySetting model.Setting
	if err := db.Model(model.Setting{}).Where("`key` = ?", "defaultResetDay").First(&daySetting).Error; err == nil && daySetting.Value != "" {
		if d, err := strconv.Atoi(daySetting.Value); err == nil && d >= 1 && d <= 31 {
			day = d
		}
	}
	return method, day
}

// normalizeTrafficReset 校验一组重置策略取值。
// 非法 method 必须拒绝而不是落库：数据库里存一个 cron 任务永远匹配不到的值，
// 会让该入站从此再也不重置，而且面板上看起来一切正常。
func normalizeTrafficReset(method string, day int) (string, int, error) {
	method = strings.TrimSpace(method)
	if !validResetMethods[method] {
		return "", 0, common.NewError("Invalid traffic reset method:", method)
	}
	if method == "custom_date" && (day < 1 || day > 31) {
		day = 1
	}
	return method, day, nil
}

// mergeTrafficResetPolicy 计算更新入站时最终落库的重置策略。
// 前端可能不回传这两个字段：空字符串不会命中任何 cron 任务，一旦落库
// 该入站就再也不重置了，所以字段缺失时必须保留旧值。
// changed 表示策略确实变了，调用方据此重新锚定「上次重置时间」。
func mergeTrafficResetPolicy(incoming, old *model.Inbound) (method string, day int, changed bool) {
	method = incoming.TrafficReset
	if method == "" {
		method = old.TrafficReset
	}
	day = incoming.ResetDay
	if day < 1 || day > 31 {
		if old.ResetDay >= 1 && old.ResetDay <= 31 {
			day = old.ResetDay
		} else {
			day = 1
		}
	}
	normalizedMethod, normalizedDay, err := normalizeTrafficReset(method, day)
	if err != nil {
		// 历史数据里可能残留空值/非法值，回落到全局默认而不是让编辑直接失败
		logger.Warning("Invalid traffic reset policy, falling back to defaults:", err)
		normalizedMethod, normalizedDay = defaultTrafficReset()
	}
	changed = normalizedMethod != old.TrafficReset || normalizedDay != old.ResetDay
	return normalizedMethod, normalizedDay, changed
}

// ApplyTrafficResetToAll 把指定的流量重置策略批量套用到所有入站，
// 返回实际更新的行数。用于改了 VPS 重置日之后一次性纠正历史入站。
func (s *InboundService) ApplyTrafficResetToAll(method string, day int) (int64, error) {
	if method == "" {
		method, day = defaultTrafficReset()
	}
	method, day, err := normalizeTrafficReset(method, day)
	if err != nil {
		return 0, err
	}
	// 策略刚被人工改动，同时把「上次重置时间」锚到现在：
	// 否则漏跑补偿会按新日期判断本月已过，立刻把当期流量清掉一次。
	res := database.GetDB().Model(model.Inbound{}).Where("1 = 1").Updates(map[string]any{
		"traffic_reset":           method,
		"reset_day":               day,
		"last_traffic_reset_time": time.Now().UnixMilli(),
	})
	return res.RowsAffected, res.Error
}

func (s *InboundService) AddInbound(inbound *model.Inbound) (*model.Inbound, bool, error) {
	// 入站没指定重置策略时回落到全局默认，
	// 这样批量脚本 / API 创建的入站也能自动继承，不再依赖前端预填
	if inbound.TrafficReset == "" {
		inbound.TrafficReset, inbound.ResetDay = defaultTrafficReset()
	}
	method, resetDay, normErr := normalizeTrafficReset(inbound.TrafficReset, inbound.ResetDay)
	if normErr != nil {
		return inbound, false, normErr
	}
	inbound.TrafficReset, inbound.ResetDay = method, resetDay
	// 新建入站把「上次重置时间」锚到现在。留 0 会被「漏跑补偿」当成
	// 本月漏跑，从而在当天夜里把刚建的入站（或导入时自带用量的入站）清零。
	if inbound.LastTrafficResetTime <= 0 {
		inbound.LastTrafficResetTime = time.Now().UnixMilli()
	}

	exist, err := s.checkPortExist(inbound.Listen, inbound.Port, 0)
	if err != nil {
		return inbound, false, err
	}
	if exist {
		return inbound, false, common.NewError("Port already exists:", inbound.Port)
	}

	existEmail, err := s.checkEmailExistForInbound(inbound)
	if err != nil {
		return inbound, false, err
	}
	if existEmail != "" {
		return inbound, false, common.NewError("Duplicate email:", existEmail)
	}

	clients, err := s.GetClients(inbound)
	if err != nil {
		return inbound, false, err
	}

	// Ensure created_at and updated_at on clients in settings
	if len(clients) > 0 {
		var settings map[string]any
		if err2 := json.Unmarshal([]byte(inbound.Settings), &settings); err2 == nil && settings != nil {
			now := time.Now().Unix() * 1000
			// Preserve original raw client map format to avoid model.Client zero-value serialization
			if rawClients, ok := settings["clients"].([]any); ok {
				for i := range rawClients {
					if raw, ok := rawClients[i].(map[string]any); ok {
						if _, exists := raw["createdAt"]; !exists {
							raw["createdAt"] = now
						}
						raw["updatedAt"] = now
					}
				}
				settings["clients"] = rawClients
			} else {
				// Fallback: use model.Client format if raw format unavailable
				updatedClients := make([]model.Client, 0, len(clients))
				for _, c := range clients {
					if c.CreatedAt == 0 {
						c.CreatedAt = now
					}
					c.UpdatedAt = now
					updatedClients = append(updatedClients, c)
				}
				settings["clients"] = updatedClients
			}
			if bs, err3 := json.MarshalIndent(settings, "", "  "); err3 == nil {
				inbound.Settings = string(bs)
			} else {
				logger.Debug("Unable to marshal inbound settings with timestamps:", err3)
			}
		} else if err2 != nil {
			logger.Debug("Unable to parse inbound settings for timestamps:", err2)
		}
	}

	// Secure client ID
	for _, client := range clients {
		switch inbound.Protocol {
		case "trojan":
			if client.Password == "" {
				return inbound, false, common.NewError("empty client ID")
			}
		case "shadowsocks":
			if client.Email == "" {
				return inbound, false, common.NewError("empty client ID")
			}
		case "hysteria", "hysteria2":
			if client.Auth == "" {
				return inbound, false, common.NewError("empty client ID")
			}
		default:
			if client.ID == "" {
				return inbound, false, common.NewError("empty client ID")
			}
		}
	}

	db := database.GetDB()
	tx := db.Begin()
	defer func() {
		if err == nil {
			tx.Commit()
		} else {
			tx.Rollback()
		}
	}()

	err = tx.Save(inbound).Error
	if err == nil {
		if len(inbound.ClientStats) == 0 {
			for _, client := range clients {
				s.AddClientStat(tx, inbound.Id, &client)
			}
		}
	} else {
		return inbound, false, err
	}

	needRestart := false
	if inbound.Enable {
		s.xrayApi.Init(p.GetAPIPort())
		inboundJson, err1 := json.MarshalIndent(inbound.GenXrayInboundConfig(), "", "  ")
		if err1 != nil {
			logger.Debug("Unable to marshal inbound config:", err1)
		}

		err1 = s.xrayApi.AddInbound(inboundJson)
		if err1 == nil {
			logger.Debug("New inbound added by api:", inbound.Tag)
		} else {
			logger.Debug("Unable to add inbound by api:", err1)
			needRestart = true
		}
		s.xrayApi.Close()
	}

	// 顺手在系统防火墙放行端口：x-ui 不会自动改防火墙，漏放行时表现为
	// “入站在跑、客户端却连不上”。失败不影响入站创建。
	s.openFirewallForInboundPort(inbound)

	// 新建入站后延迟触发一轮真实探测：新建的入站没有历史探测结果，面板会一直
	// 显示“待测”，等到下一个 10 分钟周期才更新。给 xray 一点启动时间再探测。
	go func() {
		time.Sleep(3 * time.Second)
		s.RunNodeProbes(true)
	}()

	return inbound, needRestart, err
}

// DelInbound deletes an inbound configuration by ID.
// It removes the inbound from the database and the running Xray instance if active.
// Returns whether Xray needs restart and any error.
func (s *InboundService) DelInbound(id int) (bool, error) {
	db := database.GetDB()

	var tag string
	needRestart := false
	result := db.Model(model.Inbound{}).Select("tag").Where("id = ? and enable = ?", id, true).First(&tag)
	if result.Error == nil {
		s.xrayApi.Init(p.GetAPIPort())
		err1 := s.xrayApi.DelInbound(tag)
		if err1 == nil {
			logger.Debug("Inbound deleted by api:", tag)
		} else {
			logger.Debug("Unable to delete inbound by api:", err1)
			needRestart = true
		}
		s.xrayApi.Close()
	} else {
		logger.Debug("No enabled inbound founded to removing by api", tag)
	}

	// Delete client traffics of inbounds
	err := db.Where("inbound_id = ?", id).Delete(xray.ClientTraffic{}).Error
	if err != nil {
		return false, err
	}
	inbound, err := s.GetInbound(id)
	if err != nil {
		return false, err
	}
	clients, err := s.GetClients(inbound)
	if err != nil {
		return false, err
	}
	for _, client := range clients {
		err := s.DelClientIPs(db, client.Email)
		if err != nil {
			return false, err
		}
	}

	err = db.Delete(model.Inbound{}, id).Error
	if err == nil {
		// 入站没了，顺手收掉它独占的防火墙放行规则（四道闸见 firewall.go）
		s.closeFirewallForInboundPort(inbound)
	}
	return needRestart, err
}

func (s *InboundService) GetInbound(id int) (*model.Inbound, error) {
	db := database.GetDB()
	inbound := &model.Inbound{}
	err := db.Model(model.Inbound{}).First(inbound, id).Error
	if err != nil {
		return nil, err
	}
	return inbound, nil
}

// UpdateInbound modifies an existing inbound configuration.
// It validates changes, updates the database, and syncs with the running Xray instance.
// Returns the updated inbound, whether Xray needs restart, and any error.
func (s *InboundService) UpdateInbound(inbound *model.Inbound) (*model.Inbound, bool, error) {
	exist, err := s.checkPortExist(inbound.Listen, inbound.Port, inbound.Id)
	if err != nil {
		return inbound, false, err
	}
	if exist {
		return inbound, false, common.NewError("Port already exists:", inbound.Port)
	}

	oldInbound, err := s.GetInbound(inbound.Id)
	if err != nil {
		return inbound, false, err
	}

	tag := oldInbound.Tag

	db := database.GetDB()
	tx := db.Begin()

	defer func() {
		if err != nil {
			tx.Rollback()
		} else {
			tx.Commit()
		}
	}()

	err = s.updateClientTraffics(tx, oldInbound, inbound)
	if err != nil {
		return inbound, false, err
	}

	// Ensure created_at and updated_at exist in inbound.Settings clients
	{
		var oldSettings map[string]any
		_ = json.Unmarshal([]byte(oldInbound.Settings), &oldSettings)
		emailToCreated := map[string]int64{}
		emailToOldClient := map[string]map[string]any{}
		emailToUpdated := map[string]int64{}
		if oldSettings != nil {
			if oc, ok := oldSettings["clients"].([]any); ok {
				for _, it := range oc {
					if m, ok2 := it.(map[string]any); ok2 {
						if email, ok3 := m["email"].(string); ok3 {
							emailToOldClient[email] = m
							switch v := m["created_at"].(type) {
							case float64:
								emailToCreated[email] = int64(v)
							case int64:
								emailToCreated[email] = v
							}
							switch v := m["updated_at"].(type) {
							case float64:
								emailToUpdated[email] = int64(v)
							case int64:
								emailToUpdated[email] = v
							}
						}
					}
				}
			}
		}
		var newSettings map[string]any
		if err2 := json.Unmarshal([]byte(inbound.Settings), &newSettings); err2 == nil && newSettings != nil {
			now := time.Now().Unix() * 1000
			if nSlice, ok := newSettings["clients"].([]any); ok {
				for i := range nSlice {
					if m, ok2 := nSlice[i].(map[string]any); ok2 {
						email, _ := m["email"].(string)
						// 订阅 ID 变更 → 旧 ID 进历史，保证已发出的订阅链接继续可用
						RecordSubIDHistory(emailToOldClient[email], m)
						if _, ok3 := m["created_at"]; !ok3 {
							if v, ok4 := emailToCreated[email]; ok4 && v > 0 {
								m["created_at"] = v
							} else {
								m["created_at"] = now
							}
						}
						// Preserve client's updated_at if present; do not bump on parent inbound update
						if _, hasUpdated := m["updated_at"]; !hasUpdated {
							if v, ok4 := emailToUpdated[email]; ok4 && v > 0 {
								m["updated_at"] = v
							}
						}
						nSlice[i] = m
					}
				}
				newSettings["clients"] = nSlice
				if bs, err3 := json.MarshalIndent(newSettings, "", "  "); err3 == nil {
					inbound.Settings = string(bs)
				}
			}
		}
	}

	logger.Infof("[DEVICE_LIMIT_DEBUG] UpdateInbound BEFORE copy: inbound.DeviceLimit=%d, oldInbound.DeviceLimit=%d", inbound.DeviceLimit, oldInbound.DeviceLimit)
	updatedMethod, updatedDay, policyChanged := mergeTrafficResetPolicy(inbound, oldInbound)
	inbound.TrafficReset, inbound.ResetDay = updatedMethod, updatedDay
	// 重置策略被改动时把「上次重置时间」锚到现在，避免补偿逻辑按新日期
	// 立刻把当期流量清一次。
	if policyChanged {
		oldInbound.LastTrafficResetTime = time.Now().UnixMilli()
	}

	oldInbound.Up = inbound.Up
	oldInbound.Down = inbound.Down
	oldInbound.Total = inbound.Total
	oldInbound.Remark = inbound.Remark
	oldInbound.Enable = inbound.Enable
	oldInbound.ExpiryTime = inbound.ExpiryTime
	oldInbound.TrafficReset = inbound.TrafficReset
	oldInbound.ResetDay = inbound.ResetDay
	oldInbound.Listen = inbound.Listen
	oldInbound.Port = inbound.Port
	oldInbound.Protocol = inbound.Protocol
	oldInbound.Settings = inbound.Settings
	oldInbound.StreamSettings = inbound.StreamSettings
	oldInbound.Sniffing = inbound.Sniffing
	oldInbound.DeviceLimit = inbound.DeviceLimit
	oldInbound.AllowRemote = inbound.AllowRemote
	if inbound.Listen == "" || inbound.Listen == "0.0.0.0" || inbound.Listen == "::" || inbound.Listen == "::0" {
		oldInbound.Tag = fmt.Sprintf("inbound-%v", inbound.Port)
	} else {
		oldInbound.Tag = fmt.Sprintf("inbound-%v:%v", inbound.Listen, inbound.Port)
	}

	needRestart := false
	if err := s.xrayApi.Init(p.GetAPIPort()); err != nil {
		logger.Debugf("Unable to connect to Xray API (xray may not be running): %v", err)
		needRestart = true
	} else {
		if s.xrayApi.DelInbound(tag) == nil {
			logger.Debug("Old inbound deleted by api:", tag)
		}
		if inbound.Enable {
			runtimeInbound, err2 := s.buildRuntimeInboundForAPI(tx, oldInbound)
			if err2 != nil {
				logger.Debug("Unable to prepare runtime inbound config:", err2)
				needRestart = true
			} else {
				inboundJson, err2 := json.MarshalIndent(runtimeInbound.GenXrayInboundConfig(), "", "  ")
				if err2 != nil {
					logger.Debug("Unable to marshal updated inbound config:", err2)
					needRestart = true
				} else {
					err2 = s.xrayApi.AddInbound(inboundJson)
					if err2 == nil {
						logger.Debug("Updated inbound added by api:", oldInbound.Tag)
					} else {
						logger.Debug("Unable to update inbound by api:", err2)
						needRestart = true
					}
				}
			}
		}
		s.xrayApi.Close()
	}

	logger.Infof("[DEBUG] UpdateInbound SAVING: id=%d allowRemote=%v", oldInbound.Id, oldInbound.AllowRemote)
	// 必须把保存结果写回 defer 监视的 err，否则保存失败时仍会 Commit
	err = tx.Save(oldInbound).Error
	if err != nil {
		return inbound, needRestart, err
	}

	// 编辑入站后延迟触发一轮真实探测，让端口/协议/地址改动尽快反映到面板。
	go func() {
		time.Sleep(3 * time.Second)
		s.RunNodeProbes(true)
	}()

	return inbound, needRestart, nil
}

// UpdateInboundChainProxy updates the chain proxy configuration for an inbound.
// The enable parameter controls whether the chain proxy is active.
func (s *InboundService) UpdateInboundChainProxy(id int, chainProxy string, enable bool) (bool, error) {
	db := database.GetDB()
	inbound, err := s.GetInbound(id)
	if err != nil {
		return false, err
	}
	inbound.ChainProxy = chainProxy
	inbound.EnableChainProxy = enable
	needRestart := chainProxy != ""
	err = db.Model(inbound).Updates(map[string]any{
		"chain_proxy":        chainProxy,
		"enable_chain_proxy": enable,
	}).Error
	return needRestart, err
}

// ToggleChainProxy enables or disables the chain proxy for an inbound.
// Returns needRestart=true when the toggle state changes.
func (s *InboundService) ToggleChainProxy(id int, enable bool) (bool, error) {
	db := database.GetDB()
	inbound, err := s.GetInbound(id)
	if err != nil {
		return false, err
	}
	if inbound.ChainProxy == "" {
		return false, fmt.Errorf("no chain proxy configured for inbound %d", id)
	}
	if inbound.EnableChainProxy == enable {
		return false, nil // no change
	}
	inbound.EnableChainProxy = enable
	err = db.Model(inbound).Update("enable_chain_proxy", enable).Error
	return true, err // need restart when toggled
}

// DeleteChainProxy removes the chain proxy configuration for an inbound.
// Returns needRestart=true when a config was actually removed.
func (s *InboundService) DeleteChainProxy(id int) (bool, error) {
	db := database.GetDB()
	inbound, err := s.GetInbound(id)
	if err != nil {
		return false, err
	}
	if inbound.ChainProxy == "" && !inbound.EnableChainProxy {
		return false, nil // nothing to delete
	}
	inbound.ChainProxy = ""
	inbound.EnableChainProxy = false
	err = db.Model(inbound).Updates(map[string]any{
		"chain_proxy":        "",
		"enable_chain_proxy": false,
	}).Error
	return true, err // need restart when deleted
}

func (s *InboundService) buildRuntimeInboundForAPI(tx *gorm.DB, inbound *model.Inbound) (*model.Inbound, error) {
	if inbound == nil {
		return nil, fmt.Errorf("inbound is nil")
	}

	runtimeInbound := *inbound
	settings := map[string]any{}
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		return nil, err
	}

	clients, ok := settings["clients"].([]any)
	if !ok {
		return &runtimeInbound, nil
	}

	var clientStats []xray.ClientTraffic
	err := tx.Model(xray.ClientTraffic{}).
		Where("inbound_id = ?", inbound.Id).
		Select("email", "enable").
		Find(&clientStats).Error
	if err != nil {
		return nil, err
	}

	enableMap := make(map[string]bool, len(clientStats))
	for _, clientTraffic := range clientStats {
		enableMap[clientTraffic.Email] = clientTraffic.Enable
	}

	finalClients := make([]any, 0, len(clients))
	for _, client := range clients {
		c, ok := client.(map[string]any)
		if !ok {
			continue
		}

		email, _ := c["email"].(string)
		if enable, exists := enableMap[email]; exists && !enable {
			continue
		}

		if manualEnable, ok := c["enable"].(bool); ok && !manualEnable {
			continue
		}

		finalClients = append(finalClients, c)
	}

	settings["clients"] = finalClients
	modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, err
	}
	runtimeInbound.Settings = string(modifiedSettings)

	return &runtimeInbound, nil
}

func (s *InboundService) updateClientTraffics(tx *gorm.DB, oldInbound *model.Inbound, newInbound *model.Inbound) error {
	oldClients, err := s.GetClients(oldInbound)
	if err != nil {
		return err
	}
	newClients, err := s.GetClients(newInbound)
	if err != nil {
		return err
	}

	var emailExists bool

	for _, oldClient := range oldClients {
		emailExists = false
		for _, newClient := range newClients {
			if oldClient.Email == newClient.Email {
				emailExists = true
				break
			}
		}
		if !emailExists {
			err = s.DelClientStat(tx, oldClient.Email)
			if err != nil {
				return err
			}
		}
	}
	for _, newClient := range newClients {
		emailExists = false
		for _, oldClient := range oldClients {
			if newClient.Email == oldClient.Email {
				emailExists = true
				break
			}
		}
		if !emailExists {
			err = s.AddClientStat(tx, oldInbound.Id, &newClient)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *InboundService) AddInboundClient(data *model.Inbound) (bool, error) {
	clients, err := s.GetClients(data)
	if err != nil {
		return false, err
	}

	var settings map[string]any
	err = json.Unmarshal([]byte(data.Settings), &settings)
	if err != nil {
		return false, err
	}

	interfaceClients := settings["clients"].([]any)
	// Add timestamps for new clients being appended
	nowTs := time.Now().Unix() * 1000
	for i := range interfaceClients {
		if cm, ok := interfaceClients[i].(map[string]any); ok {
			if _, ok2 := cm["created_at"]; !ok2 {
				cm["created_at"] = nowTs
			}
			cm["updated_at"] = nowTs
			// speedLimit / allowBt 不在 Xray 的 client schema 里，得手写回 JSON。
			applyClientExtraFields(cm, clients[i])
			interfaceClients[i] = cm
		}
	}
	existEmail, err := s.checkEmailsExistForClients(clients)
	if err != nil {
		return false, err
	}
	if existEmail != "" {
		return false, common.NewError("Duplicate email:", existEmail)
	}

	oldInbound, err := s.GetInbound(data.Id)
	if err != nil {
		return false, err
	}

	// Secure client ID
	for _, client := range clients {
		switch oldInbound.Protocol {
		case "trojan":
			if client.Password == "" {
				return false, common.NewError("empty client ID")
			}
		case "shadowsocks":
			if client.Email == "" {
				return false, common.NewError("empty client ID")
			}
		case "hysteria", "hysteria2":
			if client.Auth == "" {
				return false, common.NewError("empty client ID")
			}
		default:
			if client.ID == "" {
				return false, common.NewError("empty client ID")
			}
		}
	}

	var oldSettings map[string]any
	err = json.Unmarshal([]byte(oldInbound.Settings), &oldSettings)
	if err != nil {
		return false, err
	}

	oldClients := oldSettings["clients"].([]any)
	oldClients = append(oldClients, interfaceClients...)

	oldSettings["clients"] = oldClients

	newSettings, err := json.MarshalIndent(oldSettings, "", "  ")
	if err != nil {
		return false, err
	}

	oldInbound.Settings = string(newSettings)

	db := database.GetDB()
	tx := db.Begin()

	defer func() {
		if err != nil {
			tx.Rollback()
		} else {
			tx.Commit()
		}
	}()

	needRestart := false
	s.xrayApi.Init(p.GetAPIPort())
	for _, client := range clients {
		if len(client.Email) > 0 {
			s.AddClientStat(tx, data.Id, &client)
			if client.Enable {
				cipher := ""
				if oldInbound.Protocol == "shadowsocks" {
					cipher = oldSettings["method"].(string)
				}
				err1 := s.xrayApi.AddUser(string(oldInbound.Protocol), oldInbound.Tag, map[string]any{
					"email":    client.Email,
					"id":       client.ID,
					"auth":     client.Auth,
					"security": client.Security,
					"flow":     client.Flow,
					"password": client.Password,
					"cipher":   cipher,
					"level":    client.SpeedLimit,
				})
				if err1 == nil {
					logger.Debug("Client added by api:", client.Email)
				} else {
					logger.Debug("Error in adding client by api:", err1)
					needRestart = true
				}
			}
		} else {
			needRestart = true
		}
	}
	s.xrayApi.Close()

	// 必须把保存结果写回 defer 监视的 err，否则保存失败时仍会 Commit
	err = tx.Save(oldInbound).Error
	if err != nil {
		return needRestart, err
	}
	return needRestart, nil
}

func (s *InboundService) getClientPrimaryKey(protocol model.Protocol, client model.Client) string {
	switch protocol {
	case model.Trojan:
		return client.Password
	case model.Shadowsocks:
		return client.Email
	case model.Hysteria:
		return client.Auth
	default:
		return client.ID
	}
}

func (s *InboundService) writeBackClientSubID(sourceInboundID int, sourceProtocol model.Protocol, client model.Client, subID string) (bool, error) {
	client.SubID = subID
	client.UpdatedAt = time.Now().UnixMilli()
	clientID := s.getClientPrimaryKey(sourceProtocol, client)
	if clientID == "" {
		return false, common.NewError("empty client ID")
	}

	settingsBytes, err := json.Marshal(map[string][]model.Client{
		"clients": []model.Client{client},
	})
	if err != nil {
		return false, err
	}

	updatePayload := &model.Inbound{
		Id:       sourceInboundID,
		Settings: string(settingsBytes),
	}
	return s.UpdateInboundClient(updatePayload, clientID)
}

func (s *InboundService) generateRandomCredential(targetProtocol model.Protocol) string {
	switch targetProtocol {
	case model.VMESS, model.VLESS:
		return uuid.NewString()
	default:
		return strings.ReplaceAll(uuid.NewString(), "-", "")
	}
}

func (s *InboundService) buildTargetClientFromSource(source model.Client, targetProtocol model.Protocol, email string, flow string) (model.Client, error) {
	nowTs := time.Now().UnixMilli()
	target := source
	target.Email = email
	target.CreatedAt = nowTs
	target.UpdatedAt = nowTs

	target.ID = ""
	target.Password = ""
	target.Auth = ""
	target.Flow = ""

	switch targetProtocol {
	case model.VMESS:
		target.ID = s.generateRandomCredential(targetProtocol)
	case model.VLESS:
		target.ID = s.generateRandomCredential(targetProtocol)
		if flow == "xtls-rprx-vision" || flow == "xtls-rprx-vision-udp443" {
			target.Flow = flow
		}
	case model.Trojan, model.Shadowsocks:
		target.Password = s.generateRandomCredential(targetProtocol)
	case model.Hysteria:
		target.Auth = s.generateRandomCredential(targetProtocol)
	default:
		target.ID = s.generateRandomCredential(targetProtocol)
	}

	return target, nil
}

func (s *InboundService) nextAvailableCopiedEmail(originalEmail string, targetID int, occupied map[string]struct{}) string {
	base := fmt.Sprintf("%s_%d", originalEmail, targetID)
	candidate := base
	suffix := 0
	for {
		if _, exists := occupied[strings.ToLower(candidate)]; !exists {
			occupied[strings.ToLower(candidate)] = struct{}{}
			return candidate
		}
		suffix++
		candidate = fmt.Sprintf("%s_%d", base, suffix)
	}
}

func (s *InboundService) CopyInboundClients(targetInboundID int, sourceInboundID int, clientEmails []string, flow string) (*CopyClientsResult, bool, error) {
	result := &CopyClientsResult{
		Added:   []string{},
		Skipped: []string{},
		Errors:  []string{},
	}
	if targetInboundID == sourceInboundID {
		return result, false, common.NewError("source and target inbounds must be different")
	}

	targetInbound, err := s.GetInbound(targetInboundID)
	if err != nil {
		return result, false, err
	}
	sourceInbound, err := s.GetInbound(sourceInboundID)
	if err != nil {
		return result, false, err
	}

	sourceClients, err := s.GetClients(sourceInbound)
	if err != nil {
		return result, false, err
	}
	if len(sourceClients) == 0 {
		return result, false, nil
	}

	allowedEmails := map[string]struct{}{}
	if len(clientEmails) > 0 {
		for _, email := range clientEmails {
			allowedEmails[strings.ToLower(strings.TrimSpace(email))] = struct{}{}
		}
	}

	occupiedEmails := map[string]struct{}{}
	allEmails, err := s.getAllEmails()
	if err != nil {
		return result, false, err
	}
	for _, email := range allEmails {
		clean := strings.Trim(email, "\"")
		if clean != "" {
			occupiedEmails[strings.ToLower(clean)] = struct{}{}
		}
	}

	newClients := make([]model.Client, 0)
	needRestart := false
	for _, sourceClient := range sourceClients {
		originalEmail := strings.TrimSpace(sourceClient.Email)
		if originalEmail == "" {
			continue
		}
		if len(allowedEmails) > 0 {
			if _, ok := allowedEmails[strings.ToLower(originalEmail)]; !ok {
				continue
			}
		}

		if sourceClient.SubID == "" {
			newSubID := uuid.NewString()
			subNeedRestart, subErr := s.writeBackClientSubID(sourceInbound.Id, sourceInbound.Protocol, sourceClient, newSubID)
			if subErr != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("%s: failed to write source subId: %v", originalEmail, subErr))
				continue
			}
			if subNeedRestart {
				needRestart = true
			}
			sourceClient.SubID = newSubID
		}

		targetEmail := s.nextAvailableCopiedEmail(originalEmail, targetInboundID, occupiedEmails)
		targetClient, buildErr := s.buildTargetClientFromSource(sourceClient, targetInbound.Protocol, targetEmail, flow)
		if buildErr != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", originalEmail, buildErr))
			continue
		}
		newClients = append(newClients, targetClient)
		result.Added = append(result.Added, targetEmail)
	}

	if len(newClients) == 0 {
		return result, needRestart, nil
	}

	settingsPayload, err := json.Marshal(map[string][]model.Client{
		"clients": newClients,
	})
	if err != nil {
		return result, needRestart, err
	}

	addNeedRestart, err := s.AddInboundClient(&model.Inbound{
		Id:       targetInboundID,
		Settings: string(settingsPayload),
	})
	if err != nil {
		return result, needRestart, err
	}
	if addNeedRestart {
		needRestart = true
	}

	return result, needRestart, nil
}

func (s *InboundService) DelInboundClient(inboundId int, clientId string) (bool, error) {
	oldInbound, err := s.GetInbound(inboundId)
	if err != nil {
		logger.Error("Load Old Data Error")
		return false, err
	}
	var settings map[string]any
	err = json.Unmarshal([]byte(oldInbound.Settings), &settings)
	if err != nil {
		return false, err
	}

	email := ""
	client_key := "id"
	switch oldInbound.Protocol {
	case "trojan":
		client_key = "password"
	case "shadowsocks":
		client_key = "email"
	case "hysteria", "hysteria2":
		client_key = "auth"
	}

	interfaceClients := settings["clients"].([]any)
	var newClients []any
	needApiDel := false
	for _, client := range interfaceClients {
		c := client.(map[string]any)
		c_id := c[client_key].(string)
		if c_id == clientId {
			email, _ = c["email"].(string)
			needApiDel, _ = c["enable"].(bool)
		} else {
			newClients = append(newClients, client)
		}
	}

	if len(newClients) == 0 {
		return false, common.NewError("no client remained in Inbound")
	}

	settings["clients"] = newClients
	newSettings, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, err
	}

	oldInbound.Settings = string(newSettings)

	db := database.GetDB()

	err = s.DelClientIPs(db, email)
	if err != nil {
		logger.Error("Error in delete client IPs")
		return false, err
	}
	needRestart := false

	if len(email) > 0 {
		notDepleted := true
		err = db.Model(xray.ClientTraffic{}).Select("enable").Where("email = ?", email).First(&notDepleted).Error
		if err != nil {
			logger.Error("Get stats error")
			return false, err
		}
		err = s.DelClientStat(db, email)
		if err != nil {
			logger.Error("Delete stats Data Error")
			return false, err
		}
		if needApiDel && notDepleted {
			s.xrayApi.Init(p.GetAPIPort())
			err1 := s.xrayApi.RemoveUser(oldInbound.Tag, email)
			if err1 == nil {
				logger.Debug("Client deleted by api:", email)
				needRestart = false
			} else {
				if strings.Contains(err1.Error(), fmt.Sprintf("User %s not found.", email)) {
					logger.Debug("User is already deleted. Nothing to do more...")
				} else {
					logger.Debug("Error in deleting client by api:", err1)
					needRestart = true
				}
			}
			s.xrayApi.Close()
		}
	}
	return needRestart, db.Save(oldInbound).Error
}

func (s *InboundService) UpdateInboundClient(data *model.Inbound, clientId string) (bool, error) {
	// TODO: check if TrafficReset field is updating
	clients, err := s.GetClients(data)
	if err != nil {
		return false, err
	}

	var settings map[string]any
	err = json.Unmarshal([]byte(data.Settings), &settings)
	if err != nil {
		return false, err
	}

	interfaceClients := settings["clients"].([]any)

	oldInbound, err := s.GetInbound(data.Id)
	if err != nil {
		return false, err
	}

	oldClients, err := s.GetClients(oldInbound)
	if err != nil {
		return false, err
	}

	oldEmail := ""
	newClientId := ""
	clientIndex := -1
	for index, oldClient := range oldClients {
		oldClientId := ""
		switch oldInbound.Protocol {
		case "trojan":
			oldClientId = oldClient.Password
			newClientId = clients[0].Password
		case "shadowsocks":
			oldClientId = oldClient.Email
			newClientId = clients[0].Email
		case "hysteria", "hysteria2":
			oldClientId = oldClient.Auth
			newClientId = clients[0].Auth
		default:
			oldClientId = oldClient.ID
			newClientId = clients[0].ID
		}
		if clientId == oldClientId {
			oldEmail = oldClient.Email
			clientIndex = index
			break
		}
	}

	// Validate new client ID
	if newClientId == "" || clientIndex == -1 {
		return false, common.NewError("empty client ID")
	}

	if len(clients[0].Email) > 0 && clients[0].Email != oldEmail {
		existEmail, err := s.checkEmailsExistForClients(clients)
		if err != nil {
			return false, err
		}
		if existEmail != "" {
			return false, common.NewError("Duplicate email:", existEmail)
		}
	}

	var oldSettings map[string]any
	err = json.Unmarshal([]byte(oldInbound.Settings), &oldSettings)
	if err != nil {
		return false, err
	}
	settingsClients := oldSettings["clients"].([]any)
	// Preserve created_at and set updated_at for the replacing client
	var preservedCreated any
	if clientIndex >= 0 && clientIndex < len(settingsClients) {
		if oldMap, ok := settingsClients[clientIndex].(map[string]any); ok {
			if v, ok2 := oldMap["created_at"]; ok2 {
				preservedCreated = v
			}
		}
	}
	if len(interfaceClients) > 0 {
		if newMap, ok := interfaceClients[0].(map[string]any); ok {
			if preservedCreated == nil {
				preservedCreated = time.Now().Unix() * 1000
			}
			newMap["created_at"] = preservedCreated
			newMap["updated_at"] = time.Now().Unix() * 1000
			// 订阅 ID 改了就把旧 ID 记进历史，保证老订阅链接继续可用
			if oldMap, okOld := settingsClients[clientIndex].(map[string]any); okOld {
				RecordSubIDHistory(oldMap, newMap)
			}
			// speedLimit / allowBt 不在 Xray 的 client schema 里，得手写回 JSON。
			applyClientExtraFields(newMap, clients[0])
			interfaceClients[0] = newMap
		}
	}
	settingsClients[clientIndex] = interfaceClients[0]
	oldSettings["clients"] = settingsClients

	newSettings, err := json.MarshalIndent(oldSettings, "", "  ")
	if err != nil {
		return false, err
	}

	oldInbound.Settings = string(newSettings)
	db := database.GetDB()
	tx := db.Begin()

	defer func() {
		if err != nil {
			tx.Rollback()
		} else {
			tx.Commit()
		}
	}()

	if len(clients[0].Email) > 0 {
		if len(oldEmail) > 0 {
			err = s.UpdateClientStat(tx, oldEmail, &clients[0])
			if err != nil {
				return false, err
			}
			err = s.UpdateClientIPs(tx, oldEmail, clients[0].Email)
			if err != nil {
				return false, err
			}
		} else {
			s.AddClientStat(tx, data.Id, &clients[0])
		}
	} else {
		err = s.DelClientStat(tx, oldEmail)
		if err != nil {
			return false, err
		}
		err = s.DelClientIPs(tx, oldEmail)
		if err != nil {
			return false, err
		}
	}
	needRestart := false
	// p 为 nil 表示 xray 进程对象还没建起来（二进制缺失、刚重启）。
	// 这时候没有活动连接可踢，也不能调 API；标记需要重启即可。
	if len(oldEmail) > 0 && p != nil {
		s.xrayApi.Init(p.GetAPIPort())
		if oldClients[clientIndex].Enable {
			err1 := s.xrayApi.RemoveUser(oldInbound.Tag, oldEmail)
			if err1 == nil {
				logger.Debug("Old client deleted by api:", oldEmail)
			} else {
				if strings.Contains(err1.Error(), fmt.Sprintf("User %s not found.", oldEmail)) {
					logger.Debug("User is already deleted. Nothing to do more...")
				} else {
					logger.Debug("Error in deleting client by api:", err1)
					needRestart = true
				}
			}
		}
		if clients[0].Enable {
			cipher := ""
			if oldInbound.Protocol == "shadowsocks" {
				cipher = oldSettings["method"].(string)
			}
			err1 := s.xrayApi.AddUser(string(oldInbound.Protocol), oldInbound.Tag, map[string]any{
				"email":    clients[0].Email,
				"id":       clients[0].ID,
				"security": clients[0].Security,
				"flow":     clients[0].Flow,
				"auth":     clients[0].Auth,
				"password": clients[0].Password,
				"cipher":   cipher,
				"level":    clients[0].SpeedLimit,
			})
			if err1 == nil {
				logger.Debug("Client edited by api:", clients[0].Email)
			} else {
				logger.Debug("Error in adding client by api:", err1)
				needRestart = true
			}
		}
		s.xrayApi.Close()
	} else {
		logger.Debug("Client old email not found")
		needRestart = true
	}
	// 必须把保存结果写回 defer 监视的 err，否则保存失败时仍会 Commit
	err = tx.Save(oldInbound).Error
	if err != nil {
		return needRestart, err
	}
	return needRestart, nil
}

func (s *InboundService) AddTraffic(inboundTraffics []*xray.Traffic, clientTraffics []*xray.ClientTraffic) (error, bool) {
	db := database.GetDB()
	tx := db.Begin()

	// 只有「累加流量」本身失败才回滚。调用方已经把 xray 侧的计数器清零了，
	// 一旦回滚，这批流量就永久消失。
	if err := s.addInboundTraffic(tx, inboundTraffics); err != nil {
		tx.Rollback()
		return err, false
	}
	if err := s.addClientTraffic(tx, clientTraffics); err != nil {
		tx.Rollback()
		return err, false
	}

	// 下面三步只决定「要不要重启 xray」。它们失败的后果是这次不重启，
	// 不能把已经累加成功的流量一起回滚，否则会在报告成功的同时丢量。
	needRestart0, count, err := s.autoRenewClients(tx)
	if err != nil {
		logger.Warning("Error in renew clients:", err)
	} else if count > 0 {
		logger.Debugf("%v clients renewed", count)
	}

	needRestart1, count, err := s.disableInvalidClients(tx)
	if err != nil {
		logger.Warning("Error in disabling invalid clients:", err)
	} else if count > 0 {
		logger.Debugf("%v clients disabled", count)
	}

	needRestart2, count, err := s.disableInvalidInbounds(tx)
	if err != nil {
		logger.Warning("Error in disabling invalid inbounds:", err)
	} else if count > 0 {
		logger.Debugf("%v inbounds disabled", count)
	}

	if err := tx.Commit().Error; err != nil {
		return err, false
	}
	return nil, (needRestart0 || needRestart1 || needRestart2)
}

func (s *InboundService) addInboundTraffic(tx *gorm.DB, traffics []*xray.Traffic) error {
	if len(traffics) == 0 {
		return nil
	}

	var err error

	for _, traffic := range traffics {
		if traffic.IsInbound {
			err = tx.Model(&model.Inbound{}).Where("tag = ?", traffic.Tag).
				Updates(map[string]any{
					"up":       gorm.Expr("up + ?", traffic.Up),
					"down":     gorm.Expr("down + ?", traffic.Down),
					"all_time": gorm.Expr("COALESCE(all_time, 0) + ?", traffic.Up+traffic.Down),
				}).Error
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *InboundService) addClientTraffic(tx *gorm.DB, traffics []*xray.ClientTraffic) (err error) {
	if len(traffics) == 0 {
		// Empty onlineUsers
		if p != nil {
			p.SetOnlineClients(make([]string, 0))
		}
		return nil
	}

	onlineClients := make([]string, 0)
	// 本轮增量按小时累计，供「近 24 小时流量」使用（整点对齐的桶）
	hourStart := time.Now().Truncate(time.Hour).UnixMilli()
	hourlyRows := make([]*model.ClientTrafficHourly, 0, len(traffics))

	emails := make([]string, 0, len(traffics))
	for _, traffic := range traffics {
		emails = append(emails, traffic.Email)
	}
	dbClientTraffics := make([]*xray.ClientTraffic, 0, len(traffics))
	err = tx.Model(xray.ClientTraffic{}).Where("email IN (?)", emails).Find(&dbClientTraffics).Error
	if err != nil {
		return err
	}

	// Avoid empty slice error
	if len(dbClientTraffics) == 0 {
		return nil
	}

	dbClientTraffics, err = s.adjustTraffics(tx, dbClientTraffics)
	if err != nil {
		return err
	}

	for dbTraffic_index := range dbClientTraffics {
		for traffic_index := range traffics {
			if dbClientTraffics[dbTraffic_index].Email == traffics[traffic_index].Email {
				dbClientTraffics[dbTraffic_index].Up += traffics[traffic_index].Up
				dbClientTraffics[dbTraffic_index].Down += traffics[traffic_index].Down
				dbClientTraffics[dbTraffic_index].AllTime += (traffics[traffic_index].Up + traffics[traffic_index].Down)

				// Add user in onlineUsers array on traffic
				if traffics[traffic_index].Up+traffics[traffic_index].Down > 0 {
					onlineClients = append(onlineClients, traffics[traffic_index].Email)
					dbClientTraffics[dbTraffic_index].LastOnline = time.Now().UnixMilli()
					hourlyRows = append(hourlyRows, &model.ClientTrafficHourly{
						Email:     traffics[traffic_index].Email,
						HourStart: hourStart,
						Up:        traffics[traffic_index].Up,
						Down:      traffics[traffic_index].Down,
					})
				}
				break
			}
		}
	}

	// Set onlineUsers (p is nil while xray is restarting)
	if p != nil {
		p.SetOnlineClients(onlineClients)
	}

	// 按 (email, 小时) 累加而不是覆盖：同一小时里跑了很多轮，要一路加下去。
	// 失败只告警不回滚 —— 主流量已经累加成功，xray 侧计数器也已清零，
	// 为了小时桶把整批流量回滚会真的丢量。
	if len(hourlyRows) > 0 {
		if hourlyErr := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "email"}, {Name: "hour_start"}},
			DoUpdates: clause.Assignments(map[string]any{"up": gorm.Expr("`up` + `excluded`.`up`"), "down": gorm.Expr("`down` + `excluded`.`down`")}),
		}).Create(&hourlyRows).Error; hourlyErr != nil {
			logger.Warning("accumulate hourly client traffic failed:", hourlyErr)
		}
	}

	// Returning the error keeps the transaction from committing a partially
	// updated traffic set when the save fails.
	err = tx.Save(dbClientTraffics).Error
	if err != nil {
		logger.Warning("AddClientTraffic update data ", err)
		return err
	}

	return nil
}

func (s *InboundService) adjustTraffics(tx *gorm.DB, dbClientTraffics []*xray.ClientTraffic) ([]*xray.ClientTraffic, error) {
	inboundIds := make([]int, 0, len(dbClientTraffics))
	for _, dbClientTraffic := range dbClientTraffics {
		if dbClientTraffic.ExpiryTime < 0 {
			inboundIds = append(inboundIds, dbClientTraffic.InboundId)
		}
	}

	if len(inboundIds) > 0 {
		var inbounds []*model.Inbound
		err := tx.Model(model.Inbound{}).Where("id IN (?)", inboundIds).Find(&inbounds).Error
		if err != nil {
			return nil, err
		}
		for inbound_index := range inbounds {
			settings := map[string]any{}
			json.Unmarshal([]byte(inbounds[inbound_index].Settings), &settings)
			clients, ok := settings["clients"].([]any)
			if ok {
				var newClients []any
				for client_index := range clients {
					c, ok := clients[client_index].(map[string]any)
					if !ok {
						continue
					}
					for traffic_index := range dbClientTraffics {
						if dbClientTraffics[traffic_index].ExpiryTime < 0 && c["email"] == dbClientTraffics[traffic_index].Email {
							oldExpiryTime, ok := c["expiryTime"].(float64)
							if !ok {
								break
							}
							newExpiryTime := (time.Now().Unix() * 1000) - int64(oldExpiryTime)
							c["expiryTime"] = newExpiryTime
							c["updated_at"] = time.Now().Unix() * 1000
							dbClientTraffics[traffic_index].ExpiryTime = newExpiryTime
							break
						}
					}
					// Backfill created_at and updated_at
					if _, ok := c["created_at"]; !ok {
						c["created_at"] = time.Now().Unix() * 1000
					}
					c["updated_at"] = time.Now().Unix() * 1000
					newClients = append(newClients, any(c))
				}
				settings["clients"] = newClients
				modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
				if err != nil {
					return nil, err
				}

				inbounds[inbound_index].Settings = string(modifiedSettings)
			}
		}
		err = tx.Save(inbounds).Error
		if err != nil {
			logger.Warning("AddClientTraffic update inbounds ", err)
			logger.Error(inbounds)
		}
	}

	return dbClientTraffics, nil
}

func (s *InboundService) autoRenewClients(tx *gorm.DB) (bool, int64, error) {
	// check for time expired
	var traffics []*xray.ClientTraffic
	now := time.Now().Unix() * 1000
	var err, err1 error

	err = tx.Model(xray.ClientTraffic{}).Where("reset > 0 and expiry_time > 0 and expiry_time <= ?", now).Find(&traffics).Error
	if err != nil {
		return false, 0, err
	}
	// return if there is no client to renew
	if len(traffics) == 0 {
		return false, 0, nil
	}

	var inbound_ids []int
	var inbounds []*model.Inbound
	needRestart := false
	var clientsToAdd []struct {
		protocol string
		tag      string
		client   map[string]any
	}

	for _, traffic := range traffics {
		inbound_ids = append(inbound_ids, traffic.InboundId)
	}
	err = tx.Model(model.Inbound{}).Where("id IN ?", inbound_ids).Find(&inbounds).Error
	if err != nil {
		return false, 0, err
	}
	for inbound_index := range inbounds {
		settings := map[string]any{}
		json.Unmarshal([]byte(inbounds[inbound_index].Settings), &settings)
		clients, ok := settings["clients"].([]any)
		if !ok {
			// Inbounds without a client list (e.g. plain tunnels) have nothing to adjust.
			continue
		}
		for client_index := range clients {
			c, ok := clients[client_index].(map[string]any)
			if !ok {
				continue
			}
			clientEmail, ok := c["email"].(string)
			if !ok {
				continue
			}
			for traffic_index, traffic := range traffics {
				if traffic.Email == clientEmail {
					newExpiryTime := traffic.ExpiryTime
					for newExpiryTime < now {
						newExpiryTime += (int64(traffic.Reset) * 86400000)
					}
					c["expiryTime"] = newExpiryTime
					traffics[traffic_index].ExpiryTime = newExpiryTime
					traffics[traffic_index].Down = 0
					traffics[traffic_index].Up = 0
					if !traffic.Enable {
						traffics[traffic_index].Enable = true
						clientsToAdd = append(clientsToAdd,
							struct {
								protocol string
								tag      string
								client   map[string]any
							}{
								protocol: string(inbounds[inbound_index].Protocol),
								tag:      inbounds[inbound_index].Tag,
								client:   c,
							})
					}
					clients[client_index] = any(c)
					break
				}
			}
		}
		settings["clients"] = clients
		newSettings, err := json.MarshalIndent(settings, "", "  ")
		if err != nil {
			return false, 0, err
		}
		inbounds[inbound_index].Settings = string(newSettings)
	}
	err = tx.Save(inbounds).Error
	if err != nil {
		return false, 0, err
	}
	err = tx.Save(traffics).Error
	if err != nil {
		return false, 0, err
	}
	if p != nil {
		err1 = s.xrayApi.Init(p.GetAPIPort())
		if err1 != nil {
			return true, int64(len(traffics)), nil
		}
		for _, clientToAdd := range clientsToAdd {
			err1 = s.xrayApi.AddUser(clientToAdd.protocol, clientToAdd.tag, clientToAdd.client)
			if err1 != nil {
				needRestart = true
			}
		}
		s.xrayApi.Close()
	}
	return needRestart, int64(len(traffics)), nil
}

func (s *InboundService) disableInvalidInbounds(tx *gorm.DB) (bool, int64, error) {
	now := time.Now().Unix() * 1000
	needRestart := false

	if p != nil {
		var tags []string
		err := tx.Table("inbounds").
			Select("inbounds.tag").
			Where("((total > 0 and up + down >= total) or (expiry_time > 0 and expiry_time <= ?)) and enable = ?", now, true).
			Scan(&tags).Error
		if err != nil {
			return false, 0, err
		}
		s.xrayApi.Init(p.GetAPIPort())
		for _, tag := range tags {
			err1 := s.xrayApi.DelInbound(tag)
			if err1 == nil {
				logger.Debug("Inbound disabled by api:", tag)
			} else {
				logger.Debug("Error in disabling inbound by api:", err1)
				needRestart = true
			}
		}
		s.xrayApi.Close()
	}

	result := tx.Model(model.Inbound{}).
		Where("((total > 0 and up + down >= total) or (expiry_time > 0 and expiry_time <= ?)) and enable = ?", now, true).
		Update("enable", false)
	err := result.Error
	count := result.RowsAffected
	return needRestart, count, err
}

func (s *InboundService) disableInvalidClients(tx *gorm.DB) (bool, int64, error) {
	now := time.Now().Unix() * 1000
	needRestart := false

	if p != nil {
		var results []struct {
			Tag   string
			Email string
		}

		err := tx.Table("inbounds").
			Select("inbounds.tag, client_traffics.email").
			Joins("JOIN client_traffics ON inbounds.id = client_traffics.inbound_id").
			Where("((client_traffics.total > 0 AND client_traffics.up + client_traffics.down >= client_traffics.total) OR (client_traffics.expiry_time > 0 AND client_traffics.expiry_time <= ?)) AND client_traffics.enable = ?", now, true).
			Scan(&results).Error
		if err != nil {
			return false, 0, err
		}
		s.xrayApi.Init(p.GetAPIPort())
		for _, result := range results {
			err1 := s.xrayApi.RemoveUser(result.Tag, result.Email)
			if err1 == nil {
				logger.Debug("Client disabled by api:", result.Email)
			} else if strings.Contains(err1.Error(), fmt.Sprintf("User %s not found.", result.Email)) {
				logger.Debug("User is already disabled. Nothing to do more...")
			} else {
				logger.Debug("Error in disabling client by api:", err1)
				needRestart = true
			}
		}
		s.xrayApi.Close()
	}
	result := tx.Model(xray.ClientTraffic{}).
		Where("((total > 0 and up + down >= total) or (expiry_time > 0 and expiry_time <= ?)) and enable = ?", now, true).
		Update("enable", false)
	err := result.Error
	count := result.RowsAffected
	return needRestart, count, err
}

func (s *InboundService) GetInboundTags() (string, error) {
	db := database.GetDB()
	var inboundTags []string
	err := db.Model(model.Inbound{}).Select("tag").Find(&inboundTags).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return "", err
	}
	tags, _ := json.Marshal(inboundTags)
	return string(tags), nil
}

func (s *InboundService) MigrationRemoveOrphanedTraffics() {
	db := database.GetDB()
	db.Exec(`
		DELETE FROM client_traffics
		WHERE email NOT IN (
			SELECT JSON_EXTRACT(client.value, '$.email')
			FROM inbounds,
				JSON_EACH(JSON_EXTRACT(inbounds.settings, '$.clients')) AS client
		)
	`)
}

// FindInboundByClientEmail finds the inbound a client belongs to by email.
func (s *InboundService) FindInboundByClientEmail(email string) (*model.Inbound, error) {
	db := database.GetDB()
	var traffic xray.ClientTraffic
	err := db.Where("email = ?", email).First(&traffic).Error
	if err != nil {
		return nil, err
	}
	return s.GetInbound(traffic.InboundId)
}

func (s *InboundService) AddClientStat(tx *gorm.DB, inboundId int, client *model.Client) error {
	clientTraffic := xray.ClientTraffic{}
	clientTraffic.InboundId = inboundId
	clientTraffic.Email = client.Email
	clientTraffic.Total = client.TotalGB
	clientTraffic.ExpiryTime = client.ExpiryTime
	clientTraffic.Enable = client.Enable
	clientTraffic.Up = 0
	clientTraffic.Down = 0
	clientTraffic.Reset = client.Reset
	result := tx.Create(&clientTraffic)
	err := result.Error
	return err
}

func (s *InboundService) UpdateClientStat(tx *gorm.DB, email string, client *model.Client) error {
	result := tx.Model(xray.ClientTraffic{}).
		Where("email = ?", email).
		Updates(map[string]any{
			"enable":      client.Enable,
			"email":       client.Email,
			"total":       client.TotalGB,
			"expiry_time": client.ExpiryTime,
			"reset":       client.Reset,
		})
	err := result.Error
	return err
}

func (s *InboundService) UpdateClientIPs(tx *gorm.DB, oldEmail string, newEmail string) error {
	return tx.Model(model.InboundClientIps{}).Where("client_email = ?", oldEmail).Update("client_email", newEmail).Error
}

func (s *InboundService) DelClientStat(tx *gorm.DB, email string) error {
	return tx.Where("email = ?", email).Delete(xray.ClientTraffic{}).Error
}

func (s *InboundService) DelClientIPs(tx *gorm.DB, email string) error {
	return tx.Where("client_email = ?", email).Delete(model.InboundClientIps{}).Error
}

func (s *InboundService) GetClientInboundByTrafficID(trafficId int) (traffic *xray.ClientTraffic, inbound *model.Inbound, err error) {
	db := database.GetDB()
	var traffics []*xray.ClientTraffic
	err = db.Model(xray.ClientTraffic{}).Where("id = ?", trafficId).Find(&traffics).Error
	if err != nil {
		logger.Warningf("Error retrieving ClientTraffic with trafficId %d: %v", trafficId, err)
		return nil, nil, err
	}
	if len(traffics) > 0 {
		inbound, err = s.GetInbound(traffics[0].InboundId)
		return traffics[0], inbound, err
	}
	return nil, nil, nil
}

func (s *InboundService) GetClientInboundByEmail(email string) (traffic *xray.ClientTraffic, inbound *model.Inbound, err error) {
	db := database.GetDB()
	var traffics []*xray.ClientTraffic
	err = db.Model(xray.ClientTraffic{}).Where("email = ?", email).Find(&traffics).Error
	if err != nil {
		logger.Warningf("Error retrieving ClientTraffic with email %s: %v", email, err)
		return nil, nil, err
	}
	if len(traffics) > 0 {
		inbound, err = s.GetInbound(traffics[0].InboundId)
		return traffics[0], inbound, err
	}
	return nil, nil, nil
}

func (s *InboundService) GetClientByEmail(clientEmail string) (*xray.ClientTraffic, *model.Client, error) {
	traffic, inbound, err := s.GetClientInboundByEmail(clientEmail)
	if err != nil {
		return nil, nil, err
	}
	if inbound == nil {
		return nil, nil, common.NewError("Inbound Not Found For Email:", clientEmail)
	}

	clients, err := s.GetClients(inbound)
	if err != nil {
		return nil, nil, err
	}

	for _, client := range clients {
		if client.Email == clientEmail {
			return traffic, &client, nil
		}
	}

	return nil, nil, common.NewError("Client Not Found In Inbound For Email:", clientEmail)
}

func (s *InboundService) SetClientTelegramUserID(trafficId int, tgId int64) (bool, error) {
	traffic, inbound, err := s.GetClientInboundByTrafficID(trafficId)
	if err != nil {
		return false, err
	}
	if inbound == nil {
		return false, common.NewError("Inbound Not Found For Traffic ID:", trafficId)
	}

	clientEmail := traffic.Email

	oldClients, err := s.GetClients(inbound)
	if err != nil {
		return false, err
	}

	clientId := ""

	for _, oldClient := range oldClients {
		if oldClient.Email == clientEmail {
			switch inbound.Protocol {
			case "trojan":
				clientId = oldClient.Password
			case "shadowsocks":
				clientId = oldClient.Email
			default:
				clientId = oldClient.ID
			}
			break
		}
	}

	if len(clientId) == 0 {
		return false, common.NewError("Client Not Found For Email:", clientEmail)
	}

	var settings map[string]any
	err = json.Unmarshal([]byte(inbound.Settings), &settings)
	if err != nil {
		return false, err
	}
	clients := settings["clients"].([]any)
	var newClients []any
	for client_index := range clients {
		c := clients[client_index].(map[string]any)
		if c["email"] == clientEmail {
			c["tgId"] = tgId
			c["updated_at"] = time.Now().Unix() * 1000
			newClients = append(newClients, any(c))
		}
	}
	settings["clients"] = newClients
	modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, err
	}
	inbound.Settings = string(modifiedSettings)
	needRestart, err := s.UpdateInboundClient(inbound, clientId)
	return needRestart, err
}

func (s *InboundService) checkIsEnabledByEmail(clientEmail string) (bool, error) {
	_, inbound, err := s.GetClientInboundByEmail(clientEmail)
	if err != nil {
		return false, err
	}
	if inbound == nil {
		return false, common.NewError("Inbound Not Found For Email:", clientEmail)
	}

	clients, err := s.GetClients(inbound)
	if err != nil {
		return false, err
	}

	isEnable := false

	for _, client := range clients {
		if client.Email == clientEmail {
			isEnable = client.Enable
			break
		}
	}

	return isEnable, err
}

func (s *InboundService) ToggleClientEnableByEmail(clientEmail string) (bool, bool, error) {
	_, inbound, err := s.GetClientInboundByEmail(clientEmail)
	if err != nil {
		return false, false, err
	}
	if inbound == nil {
		return false, false, common.NewError("Inbound Not Found For Email:", clientEmail)
	}

	oldClients, err := s.GetClients(inbound)
	if err != nil {
		return false, false, err
	}

	clientId := ""
	clientOldEnabled := false

	for _, oldClient := range oldClients {
		if oldClient.Email == clientEmail {
			switch inbound.Protocol {
			case "trojan":
				clientId = oldClient.Password
			case "shadowsocks":
				clientId = oldClient.Email
			default:
				clientId = oldClient.ID
			}
			clientOldEnabled = oldClient.Enable
			break
		}
	}

	if len(clientId) == 0 {
		return false, false, common.NewError("Client Not Found For Email:", clientEmail)
	}

	var settings map[string]any
	err = json.Unmarshal([]byte(inbound.Settings), &settings)
	if err != nil {
		return false, false, err
	}
	clients := settings["clients"].([]any)
	var newClients []any
	for client_index := range clients {
		c := clients[client_index].(map[string]any)
		if c["email"] == clientEmail {
			c["enable"] = !clientOldEnabled
			c["updated_at"] = time.Now().Unix() * 1000
			newClients = append(newClients, any(c))
		}
	}
	settings["clients"] = newClients
	modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, false, err
	}
	inbound.Settings = string(modifiedSettings)

	needRestart, err := s.UpdateInboundClient(inbound, clientId)
	if err != nil {
		return false, needRestart, err
	}

	return !clientOldEnabled, needRestart, nil
}

// SetClientEnableByEmail sets client enable state to desired value; returns (changed, needRestart, error)
func (s *InboundService) SetClientEnableByEmail(clientEmail string, enable bool) (bool, bool, error) {
	current, err := s.checkIsEnabledByEmail(clientEmail)
	if err != nil {
		return false, false, err
	}
	if current == enable {
		return false, false, nil
	}
	newEnabled, needRestart, err := s.ToggleClientEnableByEmail(clientEmail)
	if err != nil {
		return false, needRestart, err
	}
	return newEnabled == enable, needRestart, nil
}

func (s *InboundService) ResetClientIpLimitByEmail(clientEmail string, count int) (bool, error) {
	_, inbound, err := s.GetClientInboundByEmail(clientEmail)
	if err != nil {
		return false, err
	}
	if inbound == nil {
		return false, common.NewError("Inbound Not Found For Email:", clientEmail)
	}

	oldClients, err := s.GetClients(inbound)
	if err != nil {
		return false, err
	}

	clientId := ""

	for _, oldClient := range oldClients {
		if oldClient.Email == clientEmail {
			switch inbound.Protocol {
			case "trojan":
				clientId = oldClient.Password
			case "shadowsocks":
				clientId = oldClient.Email
			default:
				clientId = oldClient.ID
			}
			break
		}
	}

	if len(clientId) == 0 {
		return false, common.NewError("Client Not Found For Email:", clientEmail)
	}

	var settings map[string]any
	err = json.Unmarshal([]byte(inbound.Settings), &settings)
	if err != nil {
		return false, err
	}
	clients := settings["clients"].([]any)
	var newClients []any
	for client_index := range clients {
		c := clients[client_index].(map[string]any)
		if c["email"] == clientEmail {
			c["limitIp"] = count
			c["updated_at"] = time.Now().Unix() * 1000
			newClients = append(newClients, any(c))
		}
	}
	settings["clients"] = newClients
	modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, err
	}
	inbound.Settings = string(modifiedSettings)
	needRestart, err := s.UpdateInboundClient(inbound, clientId)
	return needRestart, err
}

func (s *InboundService) ResetClientExpiryTimeByEmail(clientEmail string, expiry_time int64) (bool, error) {
	_, inbound, err := s.GetClientInboundByEmail(clientEmail)
	if err != nil {
		return false, err
	}
	if inbound == nil {
		return false, common.NewError("Inbound Not Found For Email:", clientEmail)
	}

	oldClients, err := s.GetClients(inbound)
	if err != nil {
		return false, err
	}

	clientId := ""

	for _, oldClient := range oldClients {
		if oldClient.Email == clientEmail {
			switch inbound.Protocol {
			case "trojan":
				clientId = oldClient.Password
			case "shadowsocks":
				clientId = oldClient.Email
			default:
				clientId = oldClient.ID
			}
			break
		}
	}

	if len(clientId) == 0 {
		return false, common.NewError("Client Not Found For Email:", clientEmail)
	}

	var settings map[string]any
	err = json.Unmarshal([]byte(inbound.Settings), &settings)
	if err != nil {
		return false, err
	}
	clients := settings["clients"].([]any)
	var newClients []any
	for client_index := range clients {
		c := clients[client_index].(map[string]any)
		if c["email"] == clientEmail {
			c["expiryTime"] = expiry_time
			c["updated_at"] = time.Now().Unix() * 1000
			newClients = append(newClients, any(c))
		}
	}
	settings["clients"] = newClients
	modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, err
	}
	inbound.Settings = string(modifiedSettings)
	needRestart, err := s.UpdateInboundClient(inbound, clientId)
	return needRestart, err
}

func (s *InboundService) ResetClientTrafficLimitByEmail(clientEmail string, totalGB int) (bool, error) {
	if totalGB < 0 {
		return false, common.NewError("totalGB must be >= 0")
	}
	_, inbound, err := s.GetClientInboundByEmail(clientEmail)
	if err != nil {
		return false, err
	}
	if inbound == nil {
		return false, common.NewError("Inbound Not Found For Email:", clientEmail)
	}

	oldClients, err := s.GetClients(inbound)
	if err != nil {
		return false, err
	}

	clientId := ""

	for _, oldClient := range oldClients {
		if oldClient.Email == clientEmail {
			switch inbound.Protocol {
			case "trojan":
				clientId = oldClient.Password
			case "shadowsocks":
				clientId = oldClient.Email
			default:
				clientId = oldClient.ID
			}
			break
		}
	}

	if len(clientId) == 0 {
		return false, common.NewError("Client Not Found For Email:", clientEmail)
	}

	var settings map[string]any
	err = json.Unmarshal([]byte(inbound.Settings), &settings)
	if err != nil {
		return false, err
	}
	clients := settings["clients"].([]any)
	var newClients []any
	for client_index := range clients {
		c := clients[client_index].(map[string]any)
		if c["email"] == clientEmail {
			c["totalGB"] = totalGB * 1024 * 1024 * 1024
			c["updated_at"] = time.Now().Unix() * 1000
			newClients = append(newClients, any(c))
		}
	}
	settings["clients"] = newClients
	modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, err
	}
	inbound.Settings = string(modifiedSettings)
	needRestart, err := s.UpdateInboundClient(inbound, clientId)
	return needRestart, err
}

func (s *InboundService) ResetClientTrafficByEmail(clientEmail string) error {
	db := database.GetDB()

	// Reset traffic stats in ClientTraffic table
	result := db.Model(xray.ClientTraffic{}).
		Where("email = ?", clientEmail).
		Updates(map[string]any{"enable": true, "up": 0, "down": 0})

	err := result.Error
	if err != nil {
		return err
	}

	return nil
}

func (s *InboundService) ResetClientTraffic(id int, clientEmail string) (bool, error) {
	needRestart := false

	traffic, err := s.GetClientTrafficByEmail(clientEmail)
	if err != nil {
		return false, err
	}

	if !traffic.Enable {
		inbound, err := s.GetInbound(id)
		if err != nil {
			return false, err
		}
		clients, err := s.GetClients(inbound)
		if err != nil {
			return false, err
		}
		for _, client := range clients {
			if client.Email == clientEmail && client.Enable {
				s.xrayApi.Init(p.GetAPIPort())
				cipher := ""
				if string(inbound.Protocol) == "shadowsocks" {
					var oldSettings map[string]any
					err = json.Unmarshal([]byte(inbound.Settings), &oldSettings)
					if err != nil {
						return false, err
					}
					cipher = oldSettings["method"].(string)
				}
				err1 := s.xrayApi.AddUser(string(inbound.Protocol), inbound.Tag, map[string]any{
					"email":    client.Email,
					"id":       client.ID,
					"auth":     client.Auth,
					"security": client.Security,
					"flow":     client.Flow,
					"password": client.Password,
					"cipher":   cipher,
				})
				if err1 == nil {
					logger.Debug("Client enabled due to reset traffic:", clientEmail)
				} else {
					logger.Debug("Error in enabling client by api:", err1)
					needRestart = true
				}
				s.xrayApi.Close()
				break
			}
		}
	}

	traffic.Up = 0
	traffic.Down = 0
	traffic.Enable = true

	db := database.GetDB()
	err = db.Save(traffic).Error
	if err != nil {
		return false, err
	}

	return needRestart, nil
}

func (s *InboundService) ResetAllClientTraffics(id int) error {
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		return s.resetAllClientTrafficsTx(tx, id)
	})
}

// resetAllClientTrafficsTx 在已有事务内把客户端流量清零，并推进入站的重置时间。
// 特意不碰 enable：周期重置不应该把管理员特意禁用的客户端（欠费、滥用）
// 静默重新启用。
func (s *InboundService) resetAllClientTrafficsTx(tx *gorm.DB, id int) error {
	now := time.Now().Unix() * 1000

	whereText := "inbound_id "
	if id == -1 {
		whereText += " > ?"
	} else {
		whereText += " = ?"
	}

	// Reset client traffics
	result := tx.Model(xray.ClientTraffic{}).
		Where(whereText, id).
		Updates(map[string]any{"up": 0, "down": 0})

	if result.Error != nil {
		return result.Error
	}

	// Update lastTrafficResetTime for the inbound(s)
	inboundWhereText := "id "
	if id == -1 {
		inboundWhereText += " > ?"
	} else {
		inboundWhereText += " = ?"
	}

	result = tx.Model(model.Inbound{}).
		Where(inboundWhereText, id).
		Update("last_traffic_reset_time", now)

	return result.Error
}

// snapshotTrafficHistoryTx 在重置前把当期用量写入历史表。
// 入站合计写一条 email="" 的记录，各客户端各写一条。
func (s *InboundService) snapshotTrafficHistoryTx(tx *gorm.DB, id int, reason string, periodEnd int64) error {
	var inbound model.Inbound
	if err := tx.Model(model.Inbound{}).Where("id = ?", id).First(&inbound).Error; err != nil {
		return err
	}

	rows := make([]model.TrafficHistory, 0, 8)
	if inbound.Up+inbound.Down > 0 {
		rows = append(rows, model.TrafficHistory{
			InboundId:   id,
			Email:       "",
			PeriodStart: inbound.LastTrafficResetTime,
			PeriodEnd:   periodEnd,
			Up:          inbound.Up,
			Down:        inbound.Down,
			Reason:      reason,
			CreatedAt:   periodEnd,
		})
	}

	var clients []xray.ClientTraffic
	if err := tx.Model(xray.ClientTraffic{}).Where("inbound_id = ?", id).Find(&clients).Error; err != nil {
		return err
	}
	for _, c := range clients {
		if c.Up == 0 && c.Down == 0 {
			continue
		}
		rows = append(rows, model.TrafficHistory{
			InboundId:   id,
			Email:       c.Email,
			PeriodStart: inbound.LastTrafficResetTime,
			PeriodEnd:   periodEnd,
			Up:          c.Up,
			Down:        c.Down,
			Reason:      reason,
			CreatedAt:   periodEnd,
		})
	}

	if len(rows) == 0 {
		return nil
	}
	return tx.Create(&rows).Error
}

// ResetInboundTrafficWithHistory 先记录当期用量快照，再重置入站及其所有客户端的流量。
//
// 三步放在同一个事务里：只要有一部落库失败就整体回滚，否则会出现
// 「入站已归零、客户端没归零」或「快照写了两遍」的脏数据。
func (s *InboundService) ResetInboundTrafficWithHistory(id int, reason string) error {
	periodEnd := time.Now().UnixMilli()
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		if err := s.snapshotTrafficHistoryTx(tx, id, reason, periodEnd); err != nil {
			return err
		}
		if err := s.resetInboundTrafficTx(tx, id); err != nil {
			return err
		}
		return s.resetAllClientTrafficsTx(tx, id)
	})
}

// MarkTrafficResetTime 只推进「上次重置时间」，不清零。
// 当期本来就没有流量时用它，避免漏跑补偿逻辑每天重复命中同一个入站。
func (s *InboundService) MarkTrafficResetTime(id int) error {
	return database.GetDB().Model(model.Inbound{}).Where("id = ?", id).
		Update("last_traffic_reset_time", time.Now().UnixMilli()).Error
}

// PruneTrafficHistory 删除 period_end 早于 cutoff（毫秒时间戳）的快照行。
// 快照会随每个重置周期增长，需要定期裁剪；返回删除行数。
func (s *InboundService) PruneTrafficHistory(cutoff int64) (int64, error) {
	if cutoff <= 0 {
		return 0, nil
	}
	res := database.GetDB().Where("period_end < ?", cutoff).Delete(&model.TrafficHistory{})
	return res.RowsAffected, res.Error
}

// GetTrafficHistory 查询流量历史快照。
// email 为空表示只看该入站的合计（email="" 的那条）。
func (s *InboundService) GetTrafficHistory(inboundId int, email string, limit int) ([]model.TrafficHistory, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	q := database.GetDB().Model(model.TrafficHistory{}).Order("period_end DESC").Limit(limit)
	if inboundId > 0 {
		q = q.Where("inbound_id = ?", inboundId)
	}
	q = q.Where("email = ?", email)
	rows := make([]model.TrafficHistory, 0)
	err := q.Find(&rows).Error
	return rows, err
}

func (s *InboundService) ResetAllTraffics() error {
	db := database.GetDB()

	result := db.Model(model.Inbound{}).
		Where("user_id > ?", 0).
		Updates(map[string]any{"up": 0, "down": 0})

	err := result.Error
	return err
}

func (s *InboundService) ResetInboundTraffic(id int) error {
	return s.resetInboundTrafficTx(database.GetDB(), id)
}

// resetInboundTrafficTx 在调用方的事务里把入站合计流量清零。
func (s *InboundService) resetInboundTrafficTx(tx *gorm.DB, id int) error {
	result := tx.Model(model.Inbound{}).
		Where("id = ?", id).
		Updates(map[string]any{"up": 0, "down": 0})

	return result.Error
}

func (s *InboundService) DelDepletedClients(id int) (err error) {
	db := database.GetDB()
	tx := db.Begin()
	defer func() {
		if err == nil {
			tx.Commit()
		} else {
			tx.Rollback()
		}
	}()

	whereText := "reset = 0 and inbound_id "
	if id < 0 {
		whereText += "> ?"
	} else {
		whereText += "= ?"
	}

	// Only consider truly depleted clients: expired OR traffic exhausted
	now := time.Now().Unix() * 1000
	depletedClients := []xray.ClientTraffic{}
	err = db.Model(xray.ClientTraffic{}).
		Where(whereText+" and ((total > 0 and up + down >= total) or (expiry_time > 0 and expiry_time <= ?))", id, now).
		Select("inbound_id, GROUP_CONCAT(email) as email").
		Group("inbound_id").
		Find(&depletedClients).Error
	if err != nil {
		return err
	}

	for _, depletedClient := range depletedClients {
		emails := strings.Split(depletedClient.Email, ",")
		oldInbound, err := s.GetInbound(depletedClient.InboundId)
		if err != nil {
			return err
		}
		var oldSettings map[string]any
		err = json.Unmarshal([]byte(oldInbound.Settings), &oldSettings)
		if err != nil {
			return err
		}

		oldClients := oldSettings["clients"].([]any)
		var newClients []any
		for _, client := range oldClients {
			deplete := false
			c := client.(map[string]any)
			for _, email := range emails {
				if email == c["email"].(string) {
					deplete = true
					break
				}
			}
			if !deplete {
				newClients = append(newClients, client)
			}
		}
		if len(newClients) > 0 {
			oldSettings["clients"] = newClients

			newSettings, err := json.MarshalIndent(oldSettings, "", "  ")
			if err != nil {
				return err
			}

			oldInbound.Settings = string(newSettings)
			err = tx.Save(oldInbound).Error
			if err != nil {
				return err
			}
		} else {
			// Delete inbound if no client remains
			s.DelInbound(depletedClient.InboundId)
		}
	}

	// Delete stats only for truly depleted clients
	err = tx.Where(whereText+" and ((total > 0 and up + down >= total) or (expiry_time > 0 and expiry_time <= ?))", id, now).Delete(xray.ClientTraffic{}).Error
	if err != nil {
		return err
	}

	return nil
}

func (s *InboundService) GetClientTrafficTgBot(tgId int64) ([]*xray.ClientTraffic, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound

	// Retrieve inbounds where settings contain the given tgId
	err := db.Model(model.Inbound{}).Where("settings LIKE ?", fmt.Sprintf(`%%"tgId": %d%%`, tgId)).Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		logger.Errorf("Error retrieving inbounds with tgId %d: %v", tgId, err)
		return nil, err
	}

	var emails []string
	for _, inbound := range inbounds {
		clients, err := s.GetClients(inbound)
		if err != nil {
			logger.Errorf("Error retrieving clients for inbound %d: %v", inbound.Id, err)
			continue
		}
		for _, client := range clients {
			if client.TgID == tgId {
				emails = append(emails, client.Email)
			}
		}
	}

	var traffics []*xray.ClientTraffic
	err = db.Model(xray.ClientTraffic{}).Where("email IN ?", emails).Find(&traffics).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			logger.Warning("No ClientTraffic records found for emails:", emails)
			return nil, nil
		}
		logger.Errorf("Error retrieving ClientTraffic for emails %v: %v", emails, err)
		return nil, err
	}

	// Populate UUID and other client data for each traffic record
	for i := range traffics {
		if ct, client, e := s.GetClientByEmail(traffics[i].Email); e == nil && ct != nil && client != nil {
			traffics[i].Enable = client.Enable
			traffics[i].UUID = client.ID
			traffics[i].SubId = client.SubID
		}
	}

	return traffics, nil
}

func (s *InboundService) GetClientTrafficByEmail(email string) (traffic *xray.ClientTraffic, err error) {
	// Prefer retrieving along with client to reflect actual enabled state from inbound settings
	t, client, err := s.GetClientByEmail(email)
	if err != nil {
		logger.Warningf("Error retrieving ClientTraffic with email %s: %v", email, err)
		return nil, err
	}
	if t != nil && client != nil {
		t.UUID = client.ID
		t.SubId = client.SubID
		return t, nil
	}
	return nil, nil
}

func (s *InboundService) UpdateClientTrafficByEmail(email string, upload int64, download int64) error {
	db := database.GetDB()

	result := db.Model(xray.ClientTraffic{}).
		Where("email = ?", email).
		Updates(map[string]any{"up": upload, "down": download})

	err := result.Error
	if err != nil {
		logger.Warningf("Error updating ClientTraffic with email %s: %v", email, err)
		return err
	}
	return nil
}

// UpdateClientTraffic updates the total traffic limit, expiry time, and enable status for a client by email.
func (s *InboundService) UpdateClientTraffic(email string, totalGB int64, expiryTime int64, enable *bool) error {
	db := database.GetDB()
	updates := map[string]any{}
	if totalGB > 0 {
		updates["total"] = totalGB * 1073741824 // convert GB to bytes
	}
	if expiryTime > 0 {
		updates["expiry_time"] = expiryTime
	}
	if enable != nil {
		updates["enable"] = *enable
	}
	if len(updates) == 0 {
		return nil
	}
	return db.Model(xray.ClientTraffic{}).Where("email = ?", email).Updates(updates).Error
}

func (s *InboundService) GetClientTrafficByID(id string) ([]xray.ClientTraffic, error) {
	db := database.GetDB()
	var traffics []xray.ClientTraffic

	err := db.Model(xray.ClientTraffic{}).Where(`email IN(
		SELECT JSON_EXTRACT(client.value, '$.email') as email
		FROM inbounds,
	  	JSON_EACH(JSON_EXTRACT(inbounds.settings, '$.clients')) AS client
		WHERE
	  	JSON_EXTRACT(client.value, '$.id') in (?)
		)`, id).Find(&traffics).Error

	if err != nil {
		logger.Debug(err)
		return nil, err
	}
	// Reconcile enable flag with client settings per email to avoid stale DB value
	for i := range traffics {
		if ct, client, e := s.GetClientByEmail(traffics[i].Email); e == nil && ct != nil && client != nil {
			traffics[i].Enable = client.Enable
			traffics[i].UUID = client.ID
			traffics[i].SubId = client.SubID
		}
	}
	return traffics, err
}

func (s *InboundService) SearchClientTraffic(query string) (traffic *xray.ClientTraffic, err error) {
	db := database.GetDB()
	inbound := &model.Inbound{}
	traffic = &xray.ClientTraffic{}

	// Search for inbound settings that contain the query
	err = db.Model(model.Inbound{}).Where("settings LIKE ?", "%\""+query+"\"%").First(inbound).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			logger.Warningf("Inbound settings containing query %s not found: %v", query, err)
			return nil, err
		}
		logger.Errorf("Error searching for inbound settings with query %s: %v", query, err)
		return nil, err
	}

	traffic.InboundId = inbound.Id

	// Unmarshal settings to get clients
	settings := map[string][]model.Client{}
	if err := json.Unmarshal([]byte(inbound.Settings), &settings); err != nil {
		logger.Errorf("Error unmarshalling inbound settings for inbound ID %d: %v", inbound.Id, err)
		return nil, err
	}

	clients := settings["clients"]
	for _, client := range clients {
		if (client.ID == query || client.Password == query) && client.Email != "" {
			traffic.Email = client.Email
			break
		}
	}

	if traffic.Email == "" {
		logger.Warningf("No client found with query %s in inbound ID %d", query, inbound.Id)
		return nil, gorm.ErrRecordNotFound
	}

	// Retrieve ClientTraffic based on the found email
	err = db.Model(xray.ClientTraffic{}).Where("email = ?", traffic.Email).First(traffic).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			logger.Warningf("ClientTraffic for email %s not found: %v", traffic.Email, err)
			return nil, err
		}
		logger.Errorf("Error retrieving ClientTraffic for email %s: %v", traffic.Email, err)
		return nil, err
	}

	return traffic, nil
}

func (s *InboundService) GetInboundClientIps(clientEmail string) (string, error) {
	db := database.GetDB()
	InboundClientIps := &model.InboundClientIps{}
	err := db.Model(model.InboundClientIps{}).Where("client_email = ?", clientEmail).First(InboundClientIps).Error
	if err != nil {
		return "", err
	}

	if InboundClientIps.Ips == "" {
		return "", nil
	}

	// Try to parse as new format (with timestamps)
	type IPWithTimestamp struct {
		IP        string `json:"ip"`
		Timestamp int64  `json:"timestamp"`
	}

	var ipsWithTime []IPWithTimestamp
	err = json.Unmarshal([]byte(InboundClientIps.Ips), &ipsWithTime)

	// If successfully parsed as new format, return with timestamps
	if err == nil && len(ipsWithTime) > 0 {
		return InboundClientIps.Ips, nil
	}

	// Otherwise, assume it's old format (simple string array)
	// Try to parse as simple array and convert to new format
	var oldIps []string
	err = json.Unmarshal([]byte(InboundClientIps.Ips), &oldIps)
	if err == nil && len(oldIps) > 0 {
		// Convert old format to new format with current timestamp
		newIpsWithTime := make([]IPWithTimestamp, len(oldIps))
		for i, ip := range oldIps {
			newIpsWithTime[i] = IPWithTimestamp{
				IP:        ip,
				Timestamp: time.Now().Unix(),
			}
		}
		result, _ := json.Marshal(newIpsWithTime)
		return string(result), nil
	}

	// Return as-is if parsing fails
	return InboundClientIps.Ips, nil
}

func (s *InboundService) ClearClientIps(clientEmail string) error {
	db := database.GetDB()

	result := db.Model(model.InboundClientIps{}).
		Where("client_email = ?", clientEmail).
		Update("ips", "")
	err := result.Error
	if err != nil {
		return err
	}
	return nil
}

func (s *InboundService) SearchInbounds(query string) ([]*model.Inbound, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).Preload("ClientStats").Where("remark like ?", "%"+query+"%").Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	return inbounds, nil
}

func (s *InboundService) MigrationRequirements() {
	db := database.GetDB()
	tx := db.Begin()
	var err error
	defer func() {
		if err == nil {
			tx.Commit()
			if dbErr := db.Exec(`VACUUM "main"`).Error; dbErr != nil {
				logger.Warningf("VACUUM failed: %v", dbErr)
			}
		} else {
			tx.Rollback()
		}
	}()

	// Add device_limit column if not exists
	if !tx.Migrator().HasColumn(&model.Inbound{}, "device_limit") {
		err = tx.Migrator().AddColumn(&model.Inbound{}, "device_limit")
		if err != nil {
			logger.Warningf("Failed to add device_limit column: %v", err)
			return
		}
		logger.Info("Added device_limit column to inbounds table")
	}

	// Add allow_remote column if not exists
	if !tx.Migrator().HasColumn(&model.Inbound{}, "allow_remote") {
		err = tx.Migrator().AddColumn(&model.Inbound{}, "allow_remote")
		if err != nil {
			logger.Warningf("Failed to add allow_remote column: %v", err)
			return
		}
		logger.Info("Added allow_remote column to inbounds table")
	}

	// Calculate and backfill all_time from up+down for inbounds and clients
	err = tx.Exec(`
		UPDATE inbounds
		SET all_time = IFNULL(up, 0) + IFNULL(down, 0)
		WHERE IFNULL(all_time, 0) = 0 AND (IFNULL(up, 0) + IFNULL(down, 0)) > 0
	`).Error
	if err != nil {
		return
	}
	err = tx.Exec(`
		UPDATE client_traffics
		SET all_time = IFNULL(up, 0) + IFNULL(down, 0)
		WHERE IFNULL(all_time, 0) = 0 AND (IFNULL(up, 0) + IFNULL(down, 0)) > 0
	`).Error

	if err != nil {
		return
	}

	// Fix inbounds based problems
	var inbounds []*model.Inbound
	err = tx.Model(model.Inbound{}).Where("protocol IN (?)", []string{"vmess", "vless", "trojan"}).Find(&inbounds).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return
	}
	for inbound_index := range inbounds {
		settings := map[string]any{}
		json.Unmarshal([]byte(inbounds[inbound_index].Settings), &settings)
		clients, ok := settings["clients"].([]any)
		if ok {
			// Fix Client configuration problems
			var newClients []any
			for client_index := range clients {
				c := clients[client_index].(map[string]any)

				// Add email='' if it is not exists
				if _, ok := c["email"]; !ok {
					c["email"] = ""
				}

				// Convert string tgId to int64
				if _, ok := c["tgId"]; ok {
					var tgId any = c["tgId"]
					if tgIdStr, ok2 := tgId.(string); ok2 {
						tgIdInt64, err := strconv.ParseInt(strings.ReplaceAll(tgIdStr, " ", ""), 10, 64)
						if err == nil {
							c["tgId"] = tgIdInt64
						}
					}
				}

				// Remove "flow": "xtls-rprx-direct"
				if _, ok := c["flow"]; ok {
					if c["flow"] == "xtls-rprx-direct" {
						c["flow"] = ""
					}
				}
				// Backfill created_at and updated_at
				if _, ok := c["created_at"]; !ok {
					c["created_at"] = time.Now().Unix() * 1000
				}
				c["updated_at"] = time.Now().Unix() * 1000
				// Backfill speedLimit (default 0 = unlimited)
				if _, ok := c["speedLimit"]; !ok {
					c["speedLimit"] = 0
				}
				newClients = append(newClients, any(c))
			}
			settings["clients"] = newClients
			modifiedSettings, err := json.MarshalIndent(settings, "", "  ")
			if err != nil {
				return
			}

			inbounds[inbound_index].Settings = string(modifiedSettings)
		}

		// Add client traffic row for all clients which has email
		modelClients, err := s.GetClients(inbounds[inbound_index])
		if err != nil {
			return
		}
		for _, modelClient := range modelClients {
			if len(modelClient.Email) > 0 {
				var count int64
				tx.Model(xray.ClientTraffic{}).Where("email = ?", modelClient.Email).Count(&count)
				if count == 0 {
					s.AddClientStat(tx, inbounds[inbound_index].Id, &modelClient)
				}
			}
		}
	}
	tx.Save(inbounds)

	// Remove orphaned traffics
	tx.Where("inbound_id = 0").Delete(xray.ClientTraffic{})

	// Migrate old MultiDomain to External Proxy
	var externalProxy []struct {
		Id             int
		Port           int
		StreamSettings []byte
	}
	err = tx.Raw(`select id, port, stream_settings
	from inbounds
	WHERE protocol in ('vmess','vless','trojan')
	  AND json_extract(stream_settings, '$.security') = 'tls'
	  AND json_extract(stream_settings, '$.tlsSettings.settings.domains') IS NOT NULL`).Scan(&externalProxy).Error
	if err != nil || len(externalProxy) == 0 {
		return
	}

	for _, ep := range externalProxy {
		var reverses any
		var stream map[string]any
		json.Unmarshal(ep.StreamSettings, &stream)
		if tlsSettings, ok := stream["tlsSettings"].(map[string]any); ok {
			if settings, ok := tlsSettings["settings"].(map[string]any); ok {
				if domains, ok := settings["domains"].([]any); ok {
					for _, domain := range domains {
						if domainMap, ok := domain.(map[string]any); ok {
							domainMap["forceTls"] = "same"
							domainMap["port"] = ep.Port
							domainMap["dest"] = domainMap["domain"].(string)
							delete(domainMap, "domain")
						}
					}
				}
				reverses = settings["domains"]
				delete(settings, "domains")
			}
		}
		stream["externalProxy"] = reverses
		newStream, _ := json.MarshalIndent(stream, " ", "  ")
		tx.Model(model.Inbound{}).Where("id = ?", ep.Id).Update("stream_settings", newStream)
	}

	err = tx.Raw(`UPDATE inbounds
	SET tag = REPLACE(tag, '0.0.0.0:', '')
	WHERE INSTR(tag, '0.0.0.0:') > 0;`).Error
	if err != nil {
		return
	}
}

func (s *InboundService) MigrateDB() {
	s.MigrationRequirements()
	s.MigrationRemoveOrphanedTraffics()
}

func (s *InboundService) GetOnlineClients() []string {
	return p.GetOnlineClients()
}

func (s *InboundService) GetClientsLastOnline() (map[string]int64, error) {
	db := database.GetDB()
	var rows []xray.ClientTraffic
	err := db.Model(&xray.ClientTraffic{}).Select("email, last_online").Find(&rows).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	result := make(map[string]int64, len(rows))
	for _, r := range rows {
		result[r.Email] = r.LastOnline
	}
	return result, nil
}

// GetClientsTraffic24h 返回每个客户端最近 24 小时的流量合计（上行+下行，字节）。
// 桶按整点对齐，所以窗口是「含当前小时在内的最近 24 个桶」，
// 与「精确到秒的滚动 24 小时」最多差不到 1 小时，面板只用来分辨「客户端挂着还是真在用」，够用。
func (s *InboundService) GetClientsTraffic24h() (map[string]int64, error) {
	cutoff := time.Now().Add(-24 * time.Hour).Truncate(time.Hour).UnixMilli()
	var rows []struct {
		Email string
		Total int64
	}
	err := database.GetDB().Model(&model.ClientTrafficHourly{}).
		Select("email, SUM(up + down) AS total").
		Where("hour_start > ?", cutoff).
		Group("email").
		Scan(&rows).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, err
	}
	result := make(map[string]int64, len(rows))
	for _, r := range rows {
		result[r.Email] = r.Total
	}
	return result, nil
}

// PruneClientTrafficHourly 删除 hour_start 早于 cutoff（毫秒时间戳）的小时桶。
func (s *InboundService) PruneClientTrafficHourly(cutoff int64) (int64, error) {
	res := database.GetDB().Where("hour_start < ?", cutoff).Delete(&model.ClientTrafficHourly{})
	return res.RowsAffected, res.Error
}

func (s *InboundService) FilterAndSortClientEmails(emails []string) ([]string, []string, error) {
	db := database.GetDB()

	// Step 1: Get ClientTraffic records for emails in the input list
	var clients []xray.ClientTraffic
	err := db.Where("email IN ?", emails).Find(&clients).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return nil, nil, err
	}

	// Step 2: Sort clients by (Up + Down) descending
	sort.Slice(clients, func(i, j int) bool {
		return (clients[i].Up + clients[i].Down) > (clients[j].Up + clients[j].Down)
	})

	// Step 3: Extract sorted valid emails and track found ones
	validEmails := make([]string, 0, len(clients))
	found := make(map[string]bool)
	for _, client := range clients {
		validEmails = append(validEmails, client.Email)
		found[client.Email] = true
	}

	// Step 4: Identify emails that were not found in the database
	extraEmails := make([]string, 0)
	for _, email := range emails {
		if !found[email] {
			extraEmails = append(extraEmails, email)
		}
	}

	return validEmails, extraEmails, nil
}
func (s *InboundService) DelInboundClientByEmail(inboundId int, email string) (bool, error) {
	oldInbound, err := s.GetInbound(inboundId)
	if err != nil {
		logger.Error("Load Old Data Error")
		return false, err
	}

	var settings map[string]any
	if err := json.Unmarshal([]byte(oldInbound.Settings), &settings); err != nil {
		return false, err
	}

	interfaceClients, ok := settings["clients"].([]any)
	if !ok {
		return false, common.NewError("invalid clients format in inbound settings")
	}

	var newClients []any
	needApiDel := false
	found := false

	for _, client := range interfaceClients {
		c, ok := client.(map[string]any)
		if !ok {
			continue
		}
		if cEmail, ok := c["email"].(string); ok && cEmail == email {
			// matched client, drop it
			found = true
			needApiDel, _ = c["enable"].(bool)
		} else {
			newClients = append(newClients, client)
		}
	}

	if !found {
		return false, common.NewError(fmt.Sprintf("client with email %s not found", email))
	}
	if len(newClients) == 0 {
		return false, common.NewError("no client remained in Inbound")
	}

	settings["clients"] = newClients
	newSettings, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, err
	}

	oldInbound.Settings = string(newSettings)

	db := database.GetDB()

	// remove IP bindings
	if err := s.DelClientIPs(db, email); err != nil {
		logger.Error("Error in delete client IPs")
		return false, err
	}

	needRestart := false

	// remove stats too
	if len(email) > 0 {
		traffic, err := s.GetClientTrafficByEmail(email)
		if err != nil {
			return false, err
		}
		if traffic != nil {
			if err := s.DelClientStat(db, email); err != nil {
				logger.Error("Delete stats Data Error")
				return false, err
			}
		}

		if needApiDel {
			s.xrayApi.Init(p.GetAPIPort())
			if err1 := s.xrayApi.RemoveUser(oldInbound.Tag, email); err1 == nil {
				logger.Debug("Client deleted by api:", email)
				needRestart = false
			} else {
				if strings.Contains(err1.Error(), fmt.Sprintf("User %s not found.", email)) {
					logger.Debug("User is already deleted. Nothing to do more...")
				} else {
					logger.Debug("Error in deleting client by api:", err1)
					needRestart = true
				}
			}
			s.xrayApi.Close()
		}
	}

	return needRestart, db.Save(oldInbound).Error
}

func getKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// BuildClientConnectUrl generates the full connection URL (vless:// vmess:// trojan:// etc.)
// including all stream/tls/reality parameters from the inbound configuration.
// externalHost is the public hostname/IP of the panel, used when inbound listens on 0.0.0.0
func (s *InboundService) BuildClientConnectUrl(inbound *model.Inbound, client *model.Client, externalHost string) string {
	protocol := string(inbound.Protocol)
	host := inbound.Listen
	if host == "" || host == "0.0.0.0" || host == "::" || host == "::0" {
		host = externalHost
	}

	var stream map[string]any
	json.Unmarshal([]byte(inbound.StreamSettings), &stream)
	sPreview := inbound.StreamSettings
	if len(sPreview) > 400 {
		sPreview = sPreview[:400]
	}
	logger.Debugf("[ConnectURL] inbound=%d streamSettings=%s", inbound.Id, sPreview)

	network := "tcp"
	security := ""
	var tlsSettings, realitySettings map[string]any

	if s, ok := stream["network"].(string); ok && s != "" {
		network = s
	}
	if s, ok := stream["security"].(string); ok && s != "" {
		security = s
	}
	if t, ok := stream["tlsSettings"].(map[string]any); ok {
		tlsSettings = t
	}
	if r, ok := stream["realitySettings"].(map[string]any); ok {
		realitySettings = r
		logger.Debugf("[ConnectURL] realitySettings found: %v", realitySettings)
	} else {
		logger.Debugf("[ConnectURL] realitySettings NOT found in stream keys: %v", getKeys(stream))
	}

	// Build URL params
	params := make([]string, 0, 8)
	params = append(params, "type="+network)
	params = append(params, "encryption=none")

	if security != "" {
		params = append(params, "security="+security)
	}

	// Add flow if present
	if client.Flow != "" {
		params = append(params, "flow="+client.Flow)
	}

	// Reality parameters (may be nested under "settings" sub-object)
	if realitySettings != nil {
		rs := realitySettings
		if inner, ok := realitySettings["settings"].(map[string]any); ok {
			rs = inner
		}
		if pbk, ok := rs["publicKey"].(string); ok && pbk != "" {
			params = append(params, "pbk="+pbk)
		}
		if fp, ok := rs["fingerprint"].(string); ok && fp != "" {
			params = append(params, "fp="+fp)
		}
		sni := ""
		if sn, ok := rs["serverName"].(string); ok && sn != "" {
			sni = sn
		} else if names, ok := realitySettings["serverNames"].([]any); ok && len(names) > 0 {
			if s, ok := names[0].(string); ok {
				sni = s
			}
		}
		if sni != "" {
			params = append(params, "sni="+sni)
		}
		if ids, ok := realitySettings["shortIds"].([]any); ok && len(ids) > 0 {
			if sid, ok := ids[0].(string); ok && sid != "" {
				params = append(params, "sid="+sid)
			}
		} else if sid, ok := rs["shortId"].(string); ok && sid != "" {
			params = append(params, "sid="+sid)
		}
		if spx, ok := rs["spiderX"].(string); ok && spx != "" {
			params = append(params, "spx="+spx)
		}
	} else if tlsSettings != nil {
		ts := tlsSettings
		if inner, ok := tlsSettings["settings"].(map[string]any); ok {
			ts = inner
		}
		if sni, ok := ts["serverName"].(string); ok && sni != "" {
			params = append(params, "sni="+sni)
		}
		if fp, ok := ts["fingerprint"].(string); ok && fp != "" {
			params = append(params, "fp="+fp)
		}
		if alpn, ok := ts["alpn"].(string); ok && alpn != "" {
			params = append(params, "alpn="+alpn)
		} else if alpnList, ok := ts["alpn"].([]any); ok && len(alpnList) > 0 {
			parts := make([]string, len(alpnList))
			for i, a := range alpnList {
				parts[i] = fmt.Sprint(a)
			}
			params = append(params, "alpn="+strings.Join(parts, ","))
		}
	}

	remark := ""
	if inbound.Remark != "" {
		remark = inbound.Remark + "-" + client.Email
	} else {
		remark = client.Email
	}

	port := fmt.Sprintf("%d", inbound.Port)
	addr := host + ":" + port

	switch model.Protocol(protocol) {
	case model.VLESS:
		return fmt.Sprintf("vless://%s@%s?%s#%s", client.ID, addr, strings.Join(params, "&"), remark)
	case model.VMESS:
		return fmt.Sprintf("vmess://%s@%s?%s#%s", client.ID, addr, strings.Join(params, "&"), remark)
	case model.Trojan:
		return fmt.Sprintf("trojan://%s@%s?%s#%s", client.Password, addr, strings.Join(params, "&"), remark)
	default:
		return fmt.Sprintf("%s://%s@%s?%s#%s", protocol, client.ID, addr, strings.Join(params, "&"), remark)
	}
}

// BatchGenerateInbounds generates 10 VLESS+TCP+Reality+Vision inbounds on ports 44301-44310.
func (s *InboundService) BatchGenerateInbounds(userId int) ([]*model.Inbound, error) {
	var created []*model.Inbound

	// 继承全局默认流量重置策略（之前这里硬编码 never，导致批量生成的入站不受默认设置影响）
	trafficReset, resetDay := defaultTrafficReset()

	// Reality target (host:port format - NO scheme prefix like https://, xray validates this)
	targets := []string{
		"addons.mozilla.org:443",
		"www.google.com:443",
		"www.microsoft.com:443",
		"www.amazon.com:443",
		"www.cloudflare.com:443",
		"www.github.com:443",
		"www.gitlab.com:443",
		"www.bing.com:443",
		"www.yahoo.com:443",
		"www.wikipedia.org:443",
	}

	// serverNames (used for SNI matching - hostname only, no scheme/port)
	serverNamesList := []string{
		"addons.mozilla.org",
		"www.google.com",
		"www.microsoft.com",
		"www.amazon.com",
		"www.cloudflare.com",
		"www.github.com",
		"www.gitlab.com",
		"www.bing.com",
		"www.yahoo.com",
		"www.wikipedia.org",
	}

	for i := 0; i < 10; i++ {
		port := 44301 + i

		// Generate UUID for client
		clientID := uuid.New().String()
		email := fmt.Sprintf("batch_%d_%s", port, clientID[:8])

		// Generate X25519 key pair via xray x25519
		keyPair, err := s.generateX25519Key()
		if err != nil {
			logger.Warning("Failed to generate X25519 key for port", port, ":", err)
			continue
		}

		// Generate short ID (random hex string, up to 8 chars)
		shortID := fmt.Sprintf("%08x", uuid.New().ID())
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}

		// Build VLESS settings JSON with one client
		settings := map[string]any{
			"clients": []map[string]any{
				{
					"id":    clientID,
					"flow":  "xtls-rprx-vision",
					"email": email,
				},
			},
			"decryption": "none",
		}
		settingsJSON, _ := json.MarshalIndent(settings, "", "  ")

		// Build Reality stream settings JSON
		// IMPORTANT: fingerprint, publicKey, spiderX, mldsa65Verify must be at the TOP LEVEL
		// of realitySettings, NOT nested under "settings" — because xray.go:182 does
		// delete(realitySettings, "settings") when building the xray config.
		streamSettings := map[string]any{
			"network":  "tcp",
			"security": "reality",
			"realitySettings": map[string]any{
				"dest":          targets[i],
				"target":        targets[i],
				"serverNames":   []string{serverNamesList[i]},
				"privateKey":    keyPair["privateKey"],
				"shortIds":      []string{shortID},
				"publicKey":     keyPair["publicKey"],
				"fingerprint":   "chrome",
				"spiderX":       "",
				"mldsa65Verify": "",
				"mldsa65Seed":   "",
				"show":          false,
				"xver":          0,
				"maxTimediff":   0,
			},
			"tcpSettings": map[string]any{
				"header": map[string]any{
					"type": "none",
				},
			},
		}
		streamJSON, _ := json.MarshalIndent(streamSettings, "", "  ")

		// Build tag
		tag := fmt.Sprintf("inbound-%v", port)

		inbound := &model.Inbound{
			UserId:         userId,
			Up:             0,
			Down:           0,
			Total:          0,
			Remark:         fmt.Sprintf("Batch-%d-VLESS+TCP+Reality+Vision", port),
			Enable:         true,
			ExpiryTime:     0,
			TrafficReset:   trafficReset,
			ResetDay:       resetDay,
			Listen:         "",
			Port:           port,
			Protocol:       "vless",
			Settings:       string(settingsJSON),
			StreamSettings: string(streamJSON),
			Tag:            tag,
			Sniffing:       `{"enabled":true,"destOverride":["http","tls","quic"],"metadataOnly":false,"routeOnly":false}`,
		}

		createdInbound, _, err := s.AddInbound(inbound)
		if err != nil {
			logger.Warning("Failed to create inbound on port", port, ":", err)
			continue
		}
		created = append(created, createdInbound)
	}

	return created, nil
}

// GenerateProtocolInbounds generates inbounds based on selected protocol types.
// Supported protocols: "vless-reality", "vmess-tcp", "shadowsocks", "trojan-tcp",
// "vless-ws", "vmess-ws", "vless-grpc", "trojan-ws"
// Each protocol gets inboundsCount inbounds on consecutive ports starting from basePort.
func (s *InboundService) GenerateProtocolInbounds(userId int, protocols []string, inboundsCount int, subId string, namePrefix string, certFile string, keyFile string) ([]*model.Inbound, error) {
	var created []*model.Inbound
	var firstErr error

	// Read default traffic reset settings from database (VPS config)
	trafficReset := "never"
	resetDay := 1
	db := database.GetDB()
	var resetMethodSetting model.Setting
	if err := db.Model(model.Setting{}).Where("`key` = ?", "defaultResetMethod").First(&resetMethodSetting).Error; err == nil && resetMethodSetting.Value != "" {
		trafficReset = resetMethodSetting.Value
	}
	var resetDaySetting model.Setting
	if err := db.Model(model.Setting{}).Where("`key` = ?", "defaultResetDay").First(&resetDaySetting).Error; err == nil && resetDaySetting.Value != "" {
		if day, err := strconv.Atoi(resetDaySetting.Value); err == nil && day >= 1 && day <= 31 {
			resetDay = day
		}
	}

	globalSeq := 0
	for pi, protocol := range protocols {
		basePort := 44301 + (pi * 100)
		for i := 0; i < inboundsCount; i++ {
			port := basePort + i
			globalSeq++

			var inbound *model.Inbound
			var err error

			switch protocol {
			case "vless-reality":
				inbound, err = s.buildVlessReality(userId, port, i, subId, namePrefix, globalSeq, trafficReset, resetDay)
			case "vmess-tcp":
				inbound, err = s.buildVmessTcp(userId, port, i, subId, namePrefix, globalSeq, trafficReset, resetDay)
			case "shadowsocks":
				inbound, err = s.buildShadowsocks(userId, port, i, subId, namePrefix, globalSeq, trafficReset, resetDay)
			case "trojan-tcp":
				inbound, err = s.buildTrojanTcp(userId, port, i, subId, namePrefix, globalSeq, trafficReset, resetDay, certFile, keyFile)
			case "vless-ws":
				inbound, err = s.buildVlessWs(userId, port, i, subId, namePrefix, globalSeq, trafficReset, resetDay)
			case "vmess-ws":
				inbound, err = s.buildVmessWs(userId, port, i, subId, namePrefix, globalSeq, trafficReset, resetDay)
			case "vless-grpc":
				inbound, err = s.buildVlessGrpc(userId, port, i, subId, namePrefix, globalSeq, trafficReset, resetDay)
			case "trojan-ws":
				inbound, err = s.buildTrojanWs(userId, port, i, subId, namePrefix, globalSeq, trafficReset, resetDay, certFile, keyFile)
			case "vless-tcp-tls":
				inbound, err = s.buildVlessTcpTls(userId, port, i, subId, namePrefix, globalSeq, trafficReset, resetDay, certFile, keyFile)
			default:
				continue
			}

			if err != nil {
				logger.Warning("Failed to build inbound for protocol", protocol, "port", port, ":", err)
				if firstErr == nil {
					firstErr = err
				}
				continue
			}

			createdInbound, _, err := s.AddInbound(inbound)
			if err != nil {
				logger.Warning("Failed to create inbound on port", port, ":", err)
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			created = append(created, createdInbound)
		}
	}

	return created, firstErr
}

// buildVlessReality builds a VLESS+TCP+Reality+Vision inbound
func (s *InboundService) buildVlessReality(userId, port, index int, subId string, namePrefix string, globalSeq int, trafficReset string, resetDay int) (*model.Inbound, error) {
	targets := []string{
		"addons.mozilla.org:443", "www.google.com:443", "www.microsoft.com:443",
		"www.amazon.com:443", "www.cloudflare.com:443", "www.github.com:443",
		"www.gitlab.com:443", "www.bing.com:443", "www.yahoo.com:443", "www.wikipedia.org:443",
	}
	serverNames := []string{
		"addons.mozilla.org", "www.google.com", "www.microsoft.com",
		"www.amazon.com", "www.cloudflare.com", "www.github.com",
		"www.gitlab.com", "www.bing.com", "www.yahoo.com", "www.wikipedia.org",
	}
	ti := index % len(targets)

	clientID := uuid.New().String()
	email := fmt.Sprintf("vless_reality_%d_%s", port, clientID[:8])

	keyPair, err := s.generateX25519Key()
	if err != nil {
		return nil, err
	}

	shortID := fmt.Sprintf("%08x", uuid.New().ID())
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}

	settings := map[string]any{
		"clients": []map[string]any{
			{"id": clientID, "flow": "xtls-rprx-vision", "email": email, "enable": true, "subId": subId},
		},
		"decryption": "none",
	}
	settingsJSON, _ := json.MarshalIndent(settings, "", "  ")

	streamSettings := map[string]any{
		"network":  "tcp",
		"security": "reality",
		"realitySettings": map[string]any{
			"dest":          targets[ti],
			"target":        targets[ti],
			"serverNames":   []string{serverNames[ti]},
			"privateKey":    keyPair["privateKey"],
			"shortIds":      []string{shortID},
			"publicKey":     keyPair["publicKey"],
			"fingerprint":   "chrome",
			"spiderX":       "",
			"mldsa65Verify": "",
			"mldsa65Seed":   "",
			"show":          false,
			"xver":          0,
			"maxTimediff":   0,
			// 面板生成分享链接时读这里（inbound.js 的 pbk 参数），缺了链接就没有公钥
			"settings": map[string]any{
				"publicKey":     keyPair["publicKey"],
				"fingerprint":   "chrome",
				"serverName":    "",
				"spiderX":       "",
				"mldsa65Verify": "",
			},
		},
		"tcpSettings": map[string]any{
			"header": map[string]any{"type": "none"},
		},
	}
	streamJSON, _ := json.MarshalIndent(streamSettings, "", "  ")

	return &model.Inbound{
		UserId:         userId,
		Up:             0,
		Down:           0,
		Total:          0,
		Remark:         fmt.Sprintf("%s-%02d", namePrefix, globalSeq),
		Enable:         true,
		ExpiryTime:     0,
		TrafficReset:   trafficReset,
		ResetDay:       resetDay,
		Listen:         "",
		Port:           port,
		Protocol:       "vless",
		Settings:       string(settingsJSON),
		StreamSettings: string(streamJSON),
		Tag:            fmt.Sprintf("inbound-%v", port),
		Sniffing:       `{"enabled":true,"destOverride":["http","tls","quic"],"metadataOnly":false,"routeOnly":false}`,
	}, nil
}

// buildVmessTcp builds a VMess+TCP+TLS inbound
func (s *InboundService) buildVmessTcp(userId, port, index int, subId string, namePrefix string, globalSeq int, trafficReset string, resetDay int) (*model.Inbound, error) {
	clientID := uuid.New().String()
	email := fmt.Sprintf("vmess_tcp_%d_%s", port, clientID[:8])

	settings := map[string]any{
		"clients": []map[string]any{
			{"id": clientID, "email": email, "enable": true, "subId": subId},
		},
	}
	settingsJSON, _ := json.MarshalIndent(settings, "", "  ")

	streamSettings := map[string]any{
		"network":  "tcp",
		"security": "none",
		"tcpSettings": map[string]any{
			"header": map[string]any{"type": "none"},
		},
	}
	streamJSON, _ := json.MarshalIndent(streamSettings, "", "  ")

	return &model.Inbound{
		UserId:         userId,
		Up:             0,
		Down:           0,
		Total:          0,
		Remark:         fmt.Sprintf("%s-%02d", namePrefix, globalSeq),
		Enable:         true,
		ExpiryTime:     0,
		TrafficReset:   trafficReset,
		ResetDay:       resetDay,
		Listen:         "",
		Port:           port,
		Protocol:       "vmess",
		Settings:       string(settingsJSON),
		StreamSettings: string(streamJSON),
		Tag:            fmt.Sprintf("inbound-%v", port),
		Sniffing:       `{"enabled":true,"destOverride":["http","tls","quic"],"metadataOnly":false,"routeOnly":false}`,
	}, nil
}

// buildShadowsocks builds a Shadowsocks+AEAD inbound
func (s *InboundService) buildShadowsocks(userId, port, index int, subId string, namePrefix string, globalSeq int, trafficReset string, resetDay int) (*model.Inbound, error) {
	password := uuid.New().String()[:24]
	email := fmt.Sprintf("ss_%d_%s", port, password[:8])

	settings := map[string]any{
		"clients": []map[string]any{
			{
				"email":    email,
				"password": password,
				"method":   "aes-256-gcm",
				"enable":   true,
				"subId":    subId,
			},
		},
		"network": "tcp,udp",
	}
	settingsJSON, _ := json.MarshalIndent(settings, "", "  ")

	streamSettings := map[string]any{
		"network":  "tcp",
		"security": "none",
		"tcpSettings": map[string]any{
			"header": map[string]any{"type": "none"},
		},
	}
	streamJSON, _ := json.MarshalIndent(streamSettings, "", "  ")

	return &model.Inbound{
		UserId:         userId,
		Up:             0,
		Down:           0,
		Total:          0,
		Remark:         fmt.Sprintf("%s-%02d", namePrefix, globalSeq),
		Enable:         true,
		ExpiryTime:     0,
		TrafficReset:   trafficReset,
		ResetDay:       resetDay,
		Listen:         "",
		Port:           port,
		Protocol:       "shadowsocks",
		Settings:       string(settingsJSON),
		StreamSettings: string(streamJSON),
		Tag:            fmt.Sprintf("inbound-%v", port),
		Sniffing:       `{"enabled":true,"destOverride":["http","tls","quic"],"metadataOnly":false,"routeOnly":false}`,
	}, nil
}

// buildTrojanTcp builds a Trojan+TCP+TLS inbound
func (s *InboundService) buildTrojanTcp(userId, port, index int, subId string, namePrefix string, globalSeq int, trafficReset string, resetDay int, certFile string, keyFile string) (*model.Inbound, error) {
	password := uuid.New().String()[:24]
	email := fmt.Sprintf("trojan_tcp_%d_%s", port, password[:8])

	settings := map[string]any{
		"clients": []map[string]any{
			{
				"password": password,
				"email":    email,
				"flow":     "",
				"enable":   true,
				"subId":    subId,
			},
		},
	}
	settingsJSON, _ := json.MarshalIndent(settings, "", "  ")

	// Trojan 协议强制要求 TLS — 自动从面板设置读取证书和域名
	if certFile == "" || keyFile == "" {
		certFile, keyFile = s.getDefaultCertPaths()
	}

	// 自动填充 SNI（从面板 webDomain）
	sniDomain := s.getPanelDomain()

	streamSettings := map[string]any{
		"network": "tcp",
		"tcpSettings": map[string]any{
			"header": map[string]any{"type": "none"},
		},
	}
	if certFile != "" && keyFile != "" {
		streamSettings["security"] = "tls"
		streamSettings["tlsSettings"] = map[string]any{
			"serverName": sniDomain,
			"minVersion": "1.2",
			"alpn":       []string{"h2", "http/1.1"},
			"certificates": []map[string]any{
				{
					"certificateFile": certFile,
					"keyFile":         keyFile,
				},
			},
		}
	} else {
		// 极不可能到达此处，保留"tls"而非"none"来明确表达 Trojan 的要求
		streamSettings["security"] = "tls"
	}
	streamJSON, _ := json.MarshalIndent(streamSettings, "", "  ")

	return &model.Inbound{
		UserId:         userId,
		Up:             0,
		Down:           0,
		Total:          0,
		Remark:         fmt.Sprintf("%s-%02d", namePrefix, globalSeq),
		Enable:         true,
		ExpiryTime:     0,
		TrafficReset:   trafficReset,
		ResetDay:       resetDay,
		Listen:         "",
		Port:           port,
		Protocol:       "trojan",
		Settings:       string(settingsJSON),
		StreamSettings: string(streamJSON),
		Tag:            fmt.Sprintf("inbound-%v", port),
		Sniffing:       `{"enabled":true,"destOverride":["http","tls","quic"],"metadataOnly":false,"routeOnly":false}`,
	}, nil
}

// buildVlessWs builds a VLESS+WS+TLS inbound
func (s *InboundService) buildVlessWs(userId, port, index int, subId string, namePrefix string, globalSeq int, trafficReset string, resetDay int) (*model.Inbound, error) {
	clientID := uuid.New().String()
	email := fmt.Sprintf("vless_ws_%d_%s", port, clientID[:8])

	settings := map[string]any{
		"clients": []map[string]any{
			{"id": clientID, "email": email, "enable": true, "subId": subId},
		},
		"decryption": "none",
	}
	settingsJSON, _ := json.MarshalIndent(settings, "", "  ")

	streamSettings := map[string]any{
		"network":  "ws",
		"security": "none",
		"wsSettings": map[string]any{
			"path":    fmt.Sprintf("/vless-ws-%d", port),
			"headers": map[string]any{},
		},
	}
	streamJSON, _ := json.MarshalIndent(streamSettings, "", "  ")

	return &model.Inbound{
		UserId:         userId,
		Up:             0,
		Down:           0,
		Total:          0,
		Remark:         fmt.Sprintf("%s-%02d", namePrefix, globalSeq),
		Enable:         true,
		ExpiryTime:     0,
		TrafficReset:   trafficReset,
		ResetDay:       resetDay,
		Listen:         "",
		Port:           port,
		Protocol:       "vless",
		Settings:       string(settingsJSON),
		StreamSettings: string(streamJSON),
		Tag:            fmt.Sprintf("inbound-%v", port),
		Sniffing:       `{"enabled":true,"destOverride":["http","tls","quic"],"metadataOnly":false,"routeOnly":false}`,
	}, nil
}

// buildVmessWs builds a VMess+WS+TLS inbound
func (s *InboundService) buildVmessWs(userId, port, index int, subId string, namePrefix string, globalSeq int, trafficReset string, resetDay int) (*model.Inbound, error) {
	clientID := uuid.New().String()
	email := fmt.Sprintf("vmess_ws_%d_%s", port, clientID[:8])

	settings := map[string]any{
		"clients": []map[string]any{
			{"id": clientID, "email": email, "enable": true, "subId": subId},
		},
	}
	settingsJSON, _ := json.MarshalIndent(settings, "", "  ")

	streamSettings := map[string]any{
		"network":  "ws",
		"security": "none",
		"wsSettings": map[string]any{
			"path":    fmt.Sprintf("/vmess-ws-%d", port),
			"headers": map[string]any{},
		},
	}
	streamJSON, _ := json.MarshalIndent(streamSettings, "", "  ")

	return &model.Inbound{
		UserId:         userId,
		Up:             0,
		Down:           0,
		Total:          0,
		Remark:         fmt.Sprintf("%s-%02d", namePrefix, globalSeq),
		Enable:         true,
		ExpiryTime:     0,
		TrafficReset:   trafficReset,
		ResetDay:       resetDay,
		Listen:         "",
		Port:           port,
		Protocol:       "vmess",
		Settings:       string(settingsJSON),
		StreamSettings: string(streamJSON),
		Tag:            fmt.Sprintf("inbound-%v", port),
		Sniffing:       `{"enabled":true,"destOverride":["http","tls","quic"],"metadataOnly":false,"routeOnly":false}`,
	}, nil
}

// buildVlessGrpc builds a VLESS+gRPC+TLS inbound
func (s *InboundService) buildVlessGrpc(userId, port, index int, subId string, namePrefix string, globalSeq int, trafficReset string, resetDay int) (*model.Inbound, error) {
	clientID := uuid.New().String()
	email := fmt.Sprintf("vless_grpc_%d_%s", port, clientID[:8])

	settings := map[string]any{
		"clients": []map[string]any{
			{"id": clientID, "email": email, "enable": true, "subId": subId},
		},
		"decryption": "none",
	}
	settingsJSON, _ := json.MarshalIndent(settings, "", "  ")

	streamSettings := map[string]any{
		"network":  "grpc",
		"security": "none",
		"grpcSettings": map[string]any{
			"serviceName": fmt.Sprintf("vless-grpc-%d", port),
			"multiMode":   false,
		},
	}
	streamJSON, _ := json.MarshalIndent(streamSettings, "", "  ")

	return &model.Inbound{
		UserId:         userId,
		Up:             0,
		Down:           0,
		Total:          0,
		Remark:         fmt.Sprintf("%s-%02d", namePrefix, globalSeq),
		Enable:         true,
		ExpiryTime:     0,
		TrafficReset:   trafficReset,
		ResetDay:       resetDay,
		Listen:         "",
		Port:           port,
		Protocol:       "vless",
		Settings:       string(settingsJSON),
		StreamSettings: string(streamJSON),
		Tag:            fmt.Sprintf("inbound-%v", port),
		Sniffing:       `{"enabled":true,"destOverride":["http","tls","quic"],"metadataOnly":false,"routeOnly":false}`,
	}, nil
}

// buildTrojanWs builds a Trojan+WS+TLS inbound
func (s *InboundService) buildTrojanWs(userId, port, index int, subId string, namePrefix string, globalSeq int, trafficReset string, resetDay int, certFile string, keyFile string) (*model.Inbound, error) {
	password := uuid.New().String()[:24]
	email := fmt.Sprintf("trojan_ws_%d_%s", port, password[:8])

	settings := map[string]any{
		"clients": []map[string]any{
			{
				"password": password,
				"email":    email,
				"flow":     "",
				"enable":   true,
				"subId":    subId,
			},
		},
	}
	settingsJSON, _ := json.MarshalIndent(settings, "", "  ")

	// Trojan 协议强制要求 TLS — 自动从面板设置读取证书和域名
	if certFile == "" || keyFile == "" {
		certFile, keyFile = s.getDefaultCertPaths()
	}
	sniDomain := s.getPanelDomain()

	streamSettings := map[string]any{
		"network": "ws",
		"wsSettings": map[string]any{
			"path":    fmt.Sprintf("/trojan-ws-%d", port),
			"headers": map[string]any{},
		},
	}
	if certFile != "" && keyFile != "" {
		streamSettings["security"] = "tls"
		streamSettings["tlsSettings"] = map[string]any{
			"serverName": sniDomain,
			"minVersion": "1.2",
			"alpn":       []string{"h2", "http/1.1"},
			"certificates": []map[string]any{
				{
					"certificateFile": certFile,
					"keyFile":         keyFile,
				},
			},
		}
	} else {
		streamSettings["security"] = "tls"
	}
	streamJSON, _ := json.MarshalIndent(streamSettings, "", "  ")

	return &model.Inbound{
		UserId:         userId,
		Up:             0,
		Down:           0,
		Total:          0,
		Remark:         fmt.Sprintf("%s-%02d", namePrefix, globalSeq),
		Enable:         true,
		ExpiryTime:     0,
		TrafficReset:   trafficReset,
		ResetDay:       resetDay,
		Listen:         "",
		Port:           port,
		Protocol:       "trojan",
		Settings:       string(settingsJSON),
		StreamSettings: string(streamJSON),
		Tag:            fmt.Sprintf("inbound-%v", port),
		Sniffing:       `{"enabled":true,"destOverride":["http","tls","quic"],"metadataOnly":false,"routeOnly":false}`,
	}, nil
}

// buildVlessTcpTls builds a VLESS+TCP+TLS inbound with SNI auto-filled from panel domain
func (s *InboundService) buildVlessTcpTls(userId, port, index int, subId string, namePrefix string, globalSeq int, trafficReset string, resetDay int, certFile string, keyFile string) (*model.Inbound, error) {
	clientID := uuid.New().String()
	email := fmt.Sprintf("vless_tcp_tls_%d_%s", port, clientID[:8])

	// Auto-detect panel domain from settings for SNI
	sniDomain := ""
	db := database.GetDB()
	var setting model.Setting
	err := db.Model(model.Setting{}).Where("`key` = ?", "webDomain").First(&setting).Error
	if err == nil && setting.Value != "" {
		sniDomain = strings.TrimSpace(setting.Value)
	}
	// Fallback if no domain is configured
	if sniDomain == "" {
		sniDomain = fmt.Sprintf("panel-%d.example.com", port)
	}

	settings := map[string]any{
		"clients": []map[string]any{
			{"id": clientID, "email": email, "enable": true, "subId": subId},
		},
		"decryption": "none",
	}
	settingsJSON, _ := json.MarshalIndent(settings, "", "  ")

	streamSettings := map[string]any{
		"network":  "tcp",
		"security": "tls",
		"tlsSettings": map[string]any{
			"serverName": sniDomain,
			"minVersion": "1.2",
			"alpn":       []string{"h2", "http/1.1"},
		},
		"tcpSettings": map[string]any{
			"header": map[string]any{"type": "none"},
		},
	}
	if certFile != "" && keyFile != "" {
		tlsSettings := streamSettings["tlsSettings"].(map[string]any)
		tlsSettings["certificates"] = []map[string]any{
			{
				"certificateFile": certFile,
				"keyFile":         keyFile,
			},
		}
	}
	streamJSON, _ := json.MarshalIndent(streamSettings, "", "  ")

	return &model.Inbound{
		UserId:         userId,
		Up:             0,
		Down:           0,
		Total:          0,
		Remark:         fmt.Sprintf("%s-%02d", namePrefix, globalSeq),
		Enable:         true,
		ExpiryTime:     0,
		TrafficReset:   trafficReset,
		ResetDay:       resetDay,
		Listen:         "",
		Port:           port,
		Protocol:       "vless",
		Settings:       string(settingsJSON),
		StreamSettings: string(streamJSON),
		Tag:            fmt.Sprintf("inbound-%v", port),
		Sniffing:       `{"enabled":true,"destOverride":["http","tls","quic"],"metadataOnly":false,"routeOnly":false}`,
	}, nil
}

// getDefaultCertPaths reads the panel's configured certificate file paths from settings.
// Returns (certFile, keyFile) — both will be empty if not configured.
func (s *InboundService) getDefaultCertPaths() (string, string) {
	db := database.GetDB()
	var certSetting, keySetting model.Setting
	certFile := ""
	keyFile := ""
	if err := db.Model(model.Setting{}).Where("`key` = ?", "certFile").First(&certSetting).Error; err == nil {
		certFile = strings.TrimSpace(certSetting.Value)
	}
	if err := db.Model(model.Setting{}).Where("`key` = ?", "keyFile").First(&keySetting).Error; err == nil {
		keyFile = strings.TrimSpace(keySetting.Value)
	}
	return certFile, keyFile
}

// getPanelDomain reads the panel's configured web domain for SNI auto-fill.
// Returns empty string if not configured.
func (s *InboundService) getPanelDomain() string {
	db := database.GetDB()
	var setting model.Setting
	if err := db.Model(model.Setting{}).Where("`key` = ?", "webDomain").First(&setting).Error; err == nil {
		return strings.TrimSpace(setting.Value)
	}
	return ""
}

// generateX25519Key runs the xray x25519 command and returns the key pair.
func (s *InboundService) generateX25519Key() (map[string]any, error) {
	binaryPath := xray.GetBinaryPath()
	cmd := exec.Command(binaryPath, "x25519")
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	if err != nil {
		return nil, err
	}

	output := out.String()

	lines := strings.Split(output, "\n")
	if len(lines) < 2 {
		return nil, fmt.Errorf("unexpected x25519 output: %s", output)
	}

	privateKeyLine := strings.Split(lines[0], ":")
	publicKeyLine := strings.Split(lines[1], ":")

	if len(privateKeyLine) < 2 || len(publicKeyLine) < 2 {
		return nil, fmt.Errorf("unexpected x25519 output format: %s", output)
	}

	privateKey := strings.TrimSpace(privateKeyLine[1])
	publicKey := strings.TrimSpace(publicKeyLine[1])

	return map[string]any{
		"privateKey": privateKey,
		"publicKey":  publicKey,
	}, nil
}

// CheckPort checks TCP connectivity to a local port and returns status + latency in milliseconds.
func (s *InboundService) CheckPort(port int) map[string]any {
	start := time.Now()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return map[string]any{
			"port":      port,
			"reachable": false,
			"latency":   0,
			"error":     err.Error(),
		}
	}
	conn.Close()
	return map[string]any{
		"port":      port,
		"reachable": true,
		"latency":   latency,
	}
}

// InboundHealth 描述单个入站的运行状态，给面板「延迟/状态」列使用。
// 注意：Listening 只表示本机端口在监听（即 xray 已载入该入站），
// 并不代表外网可达；真实链路延迟由前端测量。
type InboundHealth struct {
	Id         int   `json:"id"`
	Port       int   `json:"port"`
	Enable     bool  `json:"enable"`
	Listening  bool  `json:"listening"`
	Expired    bool  `json:"expired"`
	QuotaUsed  bool  `json:"quotaUsed"`
	ExpiryTime int64 `json:"expiryTime"`
	LastOnline int64 `json:"lastOnline"`
	// 当前客户端连进来所用的 IP 协议族数量（取内核连接表的 ESTABLISHED 连接，
	// 已排除监听套接字；v4-mapped 地址计入 ConnV4）
	ConnV4 int `json:"connV4"`
	ConnV6 int `json:"connV6"`
	// UDP 维度：QUIC 类协议（hysteria2/tuic）在内核里没有「已建立连接」，
	// 只能标出该协议族上有没有 UDP 套接字在收包。
	UdpV4 bool `json:"udpV4"`
	UdpV6 bool `json:"udpV6"`
}

// CheckInboundHealth 批量返回入站健康状态，ids 为空表示全部。
func (s *InboundService) CheckInboundHealth(ids []int) ([]InboundHealth, error) {
	db := database.GetDB()

	var inbounds []*model.Inbound
	q := db.Model(model.Inbound{})
	if len(ids) > 0 {
		q = q.Where("id IN ?", ids)
	}
	if err := q.Find(&inbounds).Error; err != nil {
		return nil, err
	}

	// 一次聚合查询取出每个入站最近一次有客户端在线的时间，避免 N+1
	type lastOnlineRow struct {
		InboundId  int   `gorm:"column:inbound_id"`
		LastOnline int64 `gorm:"column:last_online"`
	}
	var rows []lastOnlineRow
	lastOnline := make(map[int]int64, len(inbounds))
	if err := db.Raw("SELECT inbound_id, MAX(last_online) AS last_online FROM client_traffics GROUP BY inbound_id").Scan(&rows).Error; err == nil {
		for _, r := range rows {
			lastOnline[r.InboundId] = r.LastOnline
		}
	}

	// 端口探测并发执行并带短缓存：串行时 N 个入站最坏要 N×300ms，而前端每次
	// 刷新会连发三次请求来测量链路 RTT，10 个入站就是接近 9 秒的阻塞探测。
	// 并发之后总耗时约等于单次探测，缓存让同一轮刷新只真正探测一次。
	// 已关闭的入站不可能在监听，直接跳过探测。
	listening := make([]bool, len(inbounds))
	var wg sync.WaitGroup
	limit := make(chan struct{}, 8)
	for i := range inbounds {
		if !inbounds[i].Enable || inbounds[i].Port <= 0 {
			continue
		}
		wg.Add(1)
		go func(i, port int, proto model.Protocol) {
			defer wg.Done()
			limit <- struct{}{}
			defer func() { <-limit }()
			listening[i] = s.isLocalPortListeningCached(port, proto)
		}(i, inbounds[i].Port, inbounds[i].Protocol)
	}
	wg.Wait()

	// 内核连接表只需读一次，按端口把协议族套到对应入站上
	connFamilies := s.establishedConnFamilies()

	now := time.Now().UnixMilli()
	result := make([]InboundHealth, 0, len(inbounds))
	for i, ib := range inbounds {
		h := InboundHealth{
			Id:         ib.Id,
			Port:       ib.Port,
			Enable:     ib.Enable,
			ExpiryTime: ib.ExpiryTime,
			LastOnline: lastOnline[ib.Id],
		}
		h.Expired = ib.ExpiryTime > 0 && ib.ExpiryTime <= now
		h.QuotaUsed = ib.Total > 0 && ib.Up+ib.Down >= ib.Total
		h.Listening = listening[i]
		if st := connFamilies[ib.Port]; st != nil {
			h.ConnV4 = st.V4
			h.ConnV6 = st.V6
			h.UdpV4 = st.UdpV4
			h.UdpV6 = st.UdpV6
		}
		result = append(result, h)
	}
	return result, nil
}

// portProbeTTL 是端口探测结果的缓存时间。面板一次页面刷新会连发多次 /health
// 请求测量链路 RTT，缓存让这些请求复用同一轮探测结果。
const portProbeTTL = 10 * time.Second

var (
	portProbeCacheMu sync.Mutex
	portProbeCache   = make(map[int]portProbeState, 32)
)

type portProbeState struct {
	listening bool
	at        time.Time
}

// isLocalPortListeningCached 带短缓存地探测本机端口是否在监听。
func (s *InboundService) isLocalPortListeningCached(port int, protocol model.Protocol) bool {
	portProbeCacheMu.Lock()
	if state, ok := portProbeCache[port]; ok && time.Since(state.at) < portProbeTTL {
		portProbeCacheMu.Unlock()
		return state.listening
	}
	portProbeCacheMu.Unlock()

	listening := s.isLocalPortListeningProto(port, protocol)

	portProbeCacheMu.Lock()
	portProbeCache[port] = portProbeState{listening: listening, at: time.Now()}
	portProbeCacheMu.Unlock()
	return listening
}

// isLocalPortListening 检测本机是否有进程在监听该 TCP 端口。
func (s *InboundService) isLocalPortListening(port int) bool {
	if port <= 0 {
		return false
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// isLocalPortListeningProto 按协议族检测本机端口是否在监听。
// 纯 UDP 协议（wireguard / hysteria）没有 TCP 监听，TCP dial 永远失败，
// 必须改读内核 UDP 套接字表判断端口是否被绑定。
func (s *InboundService) isLocalPortListeningProto(port int, protocol model.Protocol) bool {
	if port <= 0 {
		return false
	}
	if isUDPProtocol(protocol) {
		return udpPortBound(port)
	}
	return s.isLocalPortListening(port)
}

// isUDPProtocol 报告该协议是否只走 UDP 监听（无 TCP 监听）。
func isUDPProtocol(p model.Protocol) bool {
	return p == model.WireGuard || model.IsHysteria(p)
}

// udpPortBound 读 /proc/net/udp 与 /proc/net/udp6 判断本机是否有进程绑定该 UDP 端口。
// 端口在表中以大写 hex 出现（如 8444 → "20FC"），比较时忽略大小写。
func udpPortBound(port int) bool {
	hexPort := fmt.Sprintf("%04X", port)
	for _, f := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		bs, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(bs), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			local := fields[1] // local_address = IP:PORT
			if idx := strings.LastIndex(local, ":"); idx >= 0 {
				if strings.EqualFold(local[idx+1:], hexPort) {
					return true
				}
			}
		}
	}
	return false
}

// CheckRemotePort checks TCP connectivity to a remote host:port and returns status + latency in milliseconds.
// This is used for latency detection from the server to a remote node.
func (s *InboundService) CheckRemotePort(host string, port int) map[string]any {
	// Loopback and private addresses are legitimate here (the panel tests its own
	// inbounds, and REALITY dests may be on a LAN), but cloud metadata endpoints
	// are not: 169.254.169.254 hands out credentials to anything that can reach it.
	if ip := net.ParseIP(host); ip != nil && ip.IsLinkLocalUnicast() {
		return map[string]any{
			"host":      host,
			"port":      port,
			"reachable": false,
			"latency":   0,
			"error":     "link-local/metadata addresses are not allowed",
		}
	}

	start := time.Now()
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return map[string]any{
			"host":      host,
			"port":      port,
			"reachable": false,
			"latency":   0,
			"error":     err.Error(),
		}
	}
	conn.Close()
	return map[string]any{
		"host":      host,
		"port":      port,
		"reachable": true,
		"latency":   latency,
	}
}
