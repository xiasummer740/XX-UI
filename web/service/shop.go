package service

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
	"github.com/XiaSummer740/XX-UI/logger"
	"github.com/google/uuid"
	tu "github.com/mymmrac/telego/telegoutil"
	"gorm.io/gorm"
)

// 流量商店：朋友在 Telegram 里自助下单，扫码付款后管理员点一下确认，
// 机器人自动在指定入站上开一个客户端，把订阅链接发过去。
//
// 计费模型：套餐 = 流量(GB) × 周期(月/季/年)，价格在面板「设置 → 流量商店」里改。

const (
	shopEnableKey     = "shopEnable"
	shopPlansKey      = "shopPlans"
	shopPayNoteKey    = "shopPayNote"
	shopQrURLKey      = "shopQrUrl"
	shopQr2URLKey     = "shopQrUrl2"
	shopInboundKey    = "shopInboundId"
	shopInboundIdsKey = "shopInboundIds"
	shopDailyKey      = "shopDailyLimit"
	shopLimitIPKey    = "shopLimitIp"

	orderPending  = "pending"
	orderApproved = "approved"
	orderRejected = "rejected"
	// orderReview 表示「系统没收到到账，但买家说付了」——挂起等人工核对，
	// 不再直接当过期作废，避免钱付了单子却消失。
	orderReview = "review"

	cycleMonth   = "month"
	cycleQuarter = "quarter"
	cycleYear    = "year"
)

// ShopPlan 是一个套餐档位（流量固定，三种周期各自的单价）。
type ShopPlan struct {
	Gb      int     `json:"gb"`
	Month   float64 `json:"month"`
	Quarter float64 `json:"quarter"`
	Year    float64 `json:"year"`
}

// defaultShopPlans 是初始套餐：100 / 200 / 400 / 500 GB。
func defaultShopPlans() []ShopPlan {
	return []ShopPlan{
		{Gb: 100, Month: 10, Quarter: 27, Year: 96},
		{Gb: 200, Month: 18, Quarter: 50, Year: 180},
		{Gb: 400, Month: 32, Quarter: 90, Year: 320},
		{Gb: 500, Month: 38, Quarter: 108, Year: 380},
	}
}

// ShopService 提供商店配置与订单处理。
type ShopService struct {
	settingService SettingService
	inboundService InboundService
}

func (s *ShopService) GetShopEnable() (bool, error) {
	return s.settingService.GetShopEnable()
}

func (s *ShopService) GetShopPlans() []ShopPlan {
	var ss SettingService
	raw, err := ss.getString(shopPlansKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return defaultShopPlans()
	}
	var plans []ShopPlan
	if err := json.Unmarshal([]byte(raw), &plans); err != nil || len(plans) == 0 {
		return defaultShopPlans()
	}
	// 只保留真正在售的档位：流量要大于 0，且至少有一个周期填了价格。
	valid := make([]ShopPlan, 0, len(plans))
	for _, p := range plans {
		if p.Gb > 0 && p.HasPrice() {
			valid = append(valid, p)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	return valid
}

// HasPrice 判断该档位是否至少有一个周期在售。
func (p ShopPlan) HasPrice() bool {
	return p.Month > 0 || p.Quarter > 0 || p.Year > 0
}

func (s *ShopService) SetShopPlans(plans []ShopPlan) error {
	bs, err := json.Marshal(plans)
	if err != nil {
		return err
	}
	var ss SettingService
	return ss.setString(shopPlansKey, string(bs))
}

func (s *ShopService) GetShopPayNote() string {
	var ss SettingService
	v, err := ss.getString(shopPayNoteKey)
	if err != nil {
		return ""
	}
	return v
}

func (s *ShopService) GetShopQrURL() string {
	var ss SettingService
	v, err := ss.getString(shopQrURLKey)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

// GetShopQrURL2 支付宝收款码。
func (s *ShopService) GetShopQrURL2() string {
	var ss SettingService
	v, err := ss.getString(shopQr2URLKey)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func (s *ShopService) GetShopInboundID() int {
	var ss SettingService
	v, err := ss.getInt(shopInboundKey)
	if err != nil {
		return 0
	}
	return v
}

// GetShopInboundIDs 返回投放的入站列表（一单多线路投放到多个入站）。
// 优先读 shopInboundIds（JSON 数字数组）；若未配置，兼容旧 shopInboundId（>0 时当作单元素数组）。
func (s *ShopService) GetShopInboundIDs() []int {
	var ss SettingService
	if raw, err := ss.getString(shopInboundIdsKey); err == nil && strings.TrimSpace(raw) != "" {
		var ids []int
		if json.Unmarshal([]byte(raw), &ids) == nil {
			valid := make([]int, 0, len(ids))
			for _, v := range ids {
				if v > 0 {
					valid = append(valid, v)
				}
			}
			if len(valid) > 0 {
				return valid
			}
		}
	}
	// 兼容旧配置：旧 key 是单个入站 ID
	if old := s.GetShopInboundID(); old > 0 {
		return []int{old}
	}
	return nil
}

// shopEmailRe 完整匹配商店客户端 email：tg<chatId> 或 tg<chatId>-N（N 为线路后缀）。
// chatId 允许为负（TG 群组/频道 ID 为负），但第二段后缀必须是纯数字才视为线路号。
var shopEmailRe = regexp.MustCompile(`^tg(-?\d+)(?:-(\d+))?$`)

// shopClientBaseEmail 去掉 email 的「-N」线路后缀，得到 tg<chatId> 基名。
// 例如 tg123-2 → tg123；tg123（无后缀）→ tg123；tg-100123 → tg-100123（负 chatId 原样）。
// 只在完整匹配 tg(-?\d+)(-\d+)? 时才剥后缀；非商店 email 与负 chatId 一律原样返回。
func shopClientBaseEmail(email string) string {
	email = strings.TrimSpace(email)
	if m := shopEmailRe.FindStringSubmatch(email); m != nil {
		return "tg" + m[1]
	}
	return email
}

// GetShopLimitIP 每个客户端允许的设备数，默认 2。
func (s *ShopService) GetShopLimitIP() int {
	var ss SettingService
	v, err := ss.getInt(shopLimitIPKey)
	if err != nil || v < 0 {
		return 2
	}
	return v
}

func (s *ShopService) GetShopDailyLimit() int {
	var ss SettingService
	v, err := ss.getInt(shopDailyKey)
	if err != nil || v <= 0 {
		return 3
	}
	return v
}

// cycleDays 把周期换算成天数。
func cycleDays(cycle string) int {
	switch cycle {
	case cycleQuarter:
		return 90
	case cycleYear:
		return 365
	default:
		return 30
	}
}

// cycleLabel 返回中文周期名。
func cycleLabel(cycle string) string {
	switch cycle {
	case cycleQuarter:
		return "季付"
	case cycleYear:
		return "年付"
	default:
		return "月付"
	}
}

// PriceOf 返回某档位某周期的价格，找不到返回 ok=false。
func (s *ShopService) PriceOf(gb int, cycle string) (float64, bool) {
	for _, p := range s.GetShopPlans() {
		if p.Gb != gb {
			continue
		}
		switch cycle {
		case cycleQuarter:
			return p.Quarter, p.Quarter > 0
		case cycleYear:
			return p.Year, p.Year > 0
		default:
			return p.Month, p.Month > 0
		}
	}
	return 0, false
}

// FindPlan 返回指定流量的套餐。
func (s *ShopService) FindPlan(gb int) (ShopPlan, bool) {
	for _, p := range s.GetShopPlans() {
		if p.Gb == gb {
			return p, true
		}
	}
	return ShopPlan{}, false
}

// CreateOrder 下单（pending 状态，等管理员确认收款）。
func (s *ShopService) CreateOrder(chatId int64, tgName string, gb int, cycle string, payMethod string) (*model.Order, error) {
	if _, ok := s.FindPlan(gb); !ok {
		return nil, fmt.Errorf("没有这个套餐")
	}
	price, ok := s.PriceOf(gb, cycle)
	if !ok {
		return nil, fmt.Errorf("该套餐暂不支持这个周期")
	}

	db := database.GetDB()
	now := time.Now().Unix()

	// 同一个人同时只允许 1 个待确认订单
	var pending int64
	db.Model(&model.Order{}).Where("chat_id = ? AND status = ?", chatId, orderPending).Count(&pending)
	if pending > 0 {
		return nil, fmt.Errorf("你还有未确认的订单，请等管理员确认后再下单")
	}

	// 每天下单数限制，防止被刷
	dayStart := time.Now().Truncate(24 * time.Hour).Unix()
	var today int64
	db.Model(&model.Order{}).Where("chat_id = ? AND created_at >= ?", chatId, dayStart).Count(&today)
	if int(today) >= s.GetShopDailyLimit() {
		return nil, fmt.Errorf("今天的下单次数已用完（每天最多 %d 单）", s.GetShopDailyLimit())
	}

	order := &model.Order{
		ChatId:    chatId,
		TgName:    tgName,
		PlanGb:    gb,
		Cycle:     cycle,
		Days:      cycleDays(cycle),
		Price:     price,
		Status:    orderPending,
		Remark:    payMethod,
		CreatedAt: now,
	}
	if err := db.Create(order).Error; err != nil {
		return nil, err
	}
	return order, nil
}

// GetOrder 按 ID 取订单。
func (s *ShopService) GetOrder(id int) (*model.Order, error) {
	var order model.Order
	if err := database.GetDB().First(&order, id).Error; err != nil {
		return nil, err
	}
	return &order, nil
}

// ListOrders 最近的订单。
func (s *ShopService) ListOrders(limit int) ([]*model.Order, error) {
	if limit <= 0 {
		limit = 30
	}
	var orders []*model.Order
	err := database.GetDB().Order("id desc").Limit(limit).Find(&orders).Error
	return orders, err
}

// buildShopClient 生成新客户端的 JSON。
// totalBytes 是该条线路的流量上限（多线路时按入站数均分后的字节数），subId 由订单级统一生成、多线路复用。
func buildShopClient(protocol model.Protocol, email string, totalBytes int64, days int, chatId int64, orderId int, limitIp int, tgName string, subId string) map[string]any {
	now := time.Now()
	expiry := now.AddDate(0, 0, days).UnixMilli()
	client := map[string]any{
		"email":      email,
		"limitIp":    limitIp,
		"totalGB":    totalBytes,
		"expiryTime": expiry,
		"enable":     true,
		"tgId":       chatId,
		"subId":      subId,
		"reset":      0,
		"comment":    shopClientComment(orderId, tgName, chatId),
	}
	switch strings.ToLower(string(protocol)) {
	case "trojan":
		client["password"] = uuid.NewString()
	case "shadowsocks":
		client["password"] = uuid.NewString()
	case "hysteria", "hysteria2":
		client["auth"] = uuid.NewString()
	default:
		client["id"] = uuid.NewString()
		client["flow"] = ""
	}
	return client
}

// shopClientComment 生成客户端备注：订单号 + TG 用户名，方便在列表里认人。
// TgName 形如「fe(@feyuu0)」或只有昵称，这里只取 @用户名部分。
// clientHasOrderTag 判断客户端备注里是否已经有「本单」标记（形如 bot订单#7）。
//
// 用来给叠加操作去重：同一个订单号只允许给同一条线路加一次额度。
// 末尾要跟非数字才算命中，避免 #7 被 #77 误匹配。
func clientHasOrderTag(comment string, orderId int) bool {
	if orderId <= 0 || comment == "" {
		return false
	}
	tag := fmt.Sprintf("#%d", orderId)
	for i := 0; i < len(comment); {
		j := strings.Index(comment[i:], tag)
		if j < 0 {
			return false
		}
		end := i + j + len(tag)
		if end >= len(comment) || comment[end] < '0' || comment[end] > '9' {
			return true
		}
		i = end
	}
	return false
}

func shopClientComment(orderId int, tgName string, chatId int64) string {
	base := fmt.Sprintf("bot订单#%d", orderId)
	tgName = strings.TrimSpace(tgName)
	if i := strings.Index(tgName, "@"); i >= 0 && i+1 < len(tgName) {
		// 有用户名就只显示 @handle（最好认）
		return base + " " + strings.TrimRight(tgName[i:], ") ")
	}
	// 没有用户名时，补上 TG 数字 ID，免得同名/无法辨认
	if tgName != "" {
		return fmt.Sprintf("%s %s (tg%d)", base, tgName, chatId)
	}
	if chatId > 0 {
		return fmt.Sprintf("%s (tg%d)", base, chatId)
	}
	return base
}

// orderApproving 是开通中的过渡状态：抢占成功后立刻把订单推到这里，
// 只有一个执行体能从可开通状态抢到它。卡在这个状态超过 5 分钟的对账单会放回去。
const orderApproving = "approving"

// claimableStatuses 是「还能被开通」的订单状态。
// pending 正常开通；expired / review 也必须在列——钱可能晚到，或买家催过单，
// 真实到账回调来的时候必须能补开，否则就是收钱不开货。
var claimableStatuses = []string{orderPending, orderExpired, orderReview}

// CanClaimOrder 判断某个订单状态是否还能被开通。
// 控制器在验签失败兜底时也要用，所以导出。
func CanClaimOrder(status string) bool {
	for _, s := range claimableStatuses {
		if s == status {
			return true
		}
	}
	return false
}

// recoverStuckApproving 把卡在 approving 超过 olderThan 的订单放回 pending。
//
// 为什么要它：抢占成功之后、订单落成 approved 之前，如果进程被重启、OOM 或 panic 带走，
// rollback（普通函数调用，不是 defer）不会执行，订单就永久停在 approving。
// 那时候：开通报「订单正在开通中」、驳回报「订单已处理过」、撤销要求先 approved ——
// 三条人工出路全断，只能改数据库。对账任务每 20 秒跑一次，这里顺手把它们捞回来。
func (s *ShopService) recoverStuckApproving(olderThan time.Duration) int64 {
	deadline := time.Now().Add(-olderThan).Unix()
	res := database.GetDB().Model(&model.Order{}).
		Where("status = ? AND handled_at < ?", orderApproving, deadline).
		Update("status", orderPending)
	if res.Error != nil {
		logger.Warning("[shop] 回收卡住的开通中订单失败: ", res.Error)
		return 0
	}
	if res.RowsAffected > 0 {
		logger.Warning("[shop] 有 ", res.RowsAffected, " 笔订单卡在「开通中」，已放回待确认")
	}
	return res.RowsAffected
}

// createShopClientLines 按投放的入站逐条建客户端，返回是否需要重启 xray。
// 一单多线路：subId 只生成一次、多条 client 共用；总流量按线路数均分到每条。
func (s *ShopService) createShopClientLines(order *model.Order, inbounds []*model.Inbound, email, subId string) (bool, error) {
	perLine := perLineBytes(order.PlanGb, len(inbounds))
	needRestart := false
	for i, inbound := range inbounds {
		lineEmail := email
		if i > 0 {
			lineEmail = fmt.Sprintf("%s-%d", email, i+1)
		}
		clientMap := buildShopClient(inbound.Protocol, lineEmail, perLine, order.Days, order.ChatId, order.Id, s.GetShopLimitIP(), order.TgName, subId)
		clientJSON, err := json.Marshal(clientMap)
		if err != nil {
			return needRestart, err
		}
		stub := &model.Inbound{
			Id:       inbound.Id,
			Settings: fmt.Sprintf(`{"clients":[%s]}`, string(clientJSON)),
		}
		nr, err := s.inboundService.AddInboundClient(stub)
		if err != nil {
			// 这条线路上这个 email 已经存在：多半是上一轮开通建到一半被打断，
			// 现在重试走到了同一条线路。跳过它继续建剩下的，
			// 别让整单失败（那会退化成「收钱不开货」，重试永远撞同一堵墙）。
			if strings.Contains(err.Error(), "Duplicate email") {
				logger.Warning("[shop] 入站 #", inbound.Id, " 上 ", lineEmail, " 已存在，跳过该线路")
				continue
			}
			return needRestart, fmt.Errorf("创建客户端失败（入站 #%d）: %w", inbound.Id, err)
		}
		if nr {
			needRestart = true
		}
	}
	return needRestart, nil
}

// ApproveOrder 标记订单已到账并真正开通客户端，返回订单（含客户端 email）。
//
// 并发安全：支付回调、20 秒对账轮询、管理员点按钮三条路可能同时进这个方法。
// 所以先用一条条件 UPDATE 抢占订单（抢不到 RowsAffected=0 就退出），再开通。
// 没有这一步时同一笔钱会被开通两次——extendExistingClient 会把流量和天数各叠加一遍。
func (s *ShopService) ApproveOrder(id int, adminId int64) (*model.Order, error) {
	order, err := s.GetOrder(id)
	if err != nil {
		return nil, err
	}
	if !CanClaimOrder(order.Status) {
		return nil, fmt.Errorf("订单已处理过（当前状态：%s）", order.Status)
	}

	prevStatus := order.Status
	prevHandledAt := order.HandledAt
	// 抢占时一起写 handled_at：卡死时的回收逻辑靠它判断「已经卡了多久」。
	claim := database.GetDB().Model(&model.Order{}).
		Where("id = ? AND status IN ?", id, claimableStatuses).
		Updates(map[string]any{"status": orderApproving, "handled_at": time.Now().Unix()})
	if claim.Error != nil {
		return nil, claim.Error
	}
	if claim.RowsAffected == 0 {
		if latest, gerr := s.GetOrder(id); gerr == nil {
			return nil, fmt.Errorf("订单正在开通中或已处理过（当前状态：%s）", latest.Status)
		}
		return nil, fmt.Errorf("订单 #%d 已被其他任务抢占", id)
	}

	// 中途任何失败都要把状态放回去，否则订单永久卡在 approving，谁都不能再处理。
	rollback := func(err error) (*model.Order, error) {
		database.GetDB().Model(&model.Order{}).
			Where("id = ? AND status = ?", id, orderApproving).
			Updates(map[string]any{"status": prevStatus, "handled_at": prevHandledAt})
		return nil, err
	}

	inboundIds := s.GetShopInboundIDs()
	if len(inboundIds) == 0 {
		return rollback(fmt.Errorf("还没有在「设置 → 流量商店」里选择投放的入站"))
	}
	// 逐个校验入站存在，缺一个就整体失败，避免只建一半线路。
	inbounds := make([]*model.Inbound, 0, len(inboundIds))
	for _, ibId := range inboundIds {
		ib, err := s.inboundService.GetInbound(ibId)
		if err != nil {
			return rollback(fmt.Errorf("店铺投放的入站 #%d 已经不存在了（可能被删掉了），请到「设置 → 流量商店 → 基础设置」重新选一个投放设备", ibId))
		}
		inbounds = append(inbounds, ib)
	}

	// 老买家重复购买：在全部线路上叠加流量和时长，订阅链接保持不变。
	// 判定用 shopClientsByChatId 而不是只看主线路的 tg<id>：只剩 tg123-2 时只看基名会误判成新买家。
	email := fmt.Sprintf("tg%d", order.ChatId)
	if refs, refErr := s.shopClientsByChatId(order.ChatId); refErr == nil && len(refs) > 0 {
		extended, extErr := s.extendExistingClient(order.ChatId, order.PlanGb, order.Days, order.Id, order.TgName)
		if extErr == nil && extended {
			order.Status = orderApproved
			order.ClientEmail = email
			order.LineCount = len(refs) // 续费按当前实际线路均分，撤销要用同一个基数
			order.HandledAt = time.Now().Unix()
			order.HandledBy = adminId
			if err := database.GetDB().Save(order).Error; err != nil {
				return rollback(err)
			}
			return order, nil
		}
		// 叠加失败就退回新建，别把已付款的单卡住
	}

	// 一单多线路：subId 只生成一次、多条 client 共用；总流量按线路数均分到每条。
	subId := randomSubId()
	needRestart, createErr := s.createShopClientLines(order, inbounds, email, subId)
	if createErr != nil {
		// Duplicate email 说明这个用户的客户端记录还留在某个入站里（历史残留、或上一次
		// 开通只成功了一半）。这时候直接失败就是「钱收了号没开」，而且每次重试都同样失败，
		// 订单会被永久卡住。改用叠加方式补开。
		if strings.Contains(createErr.Error(), "Duplicate email") {
			if ok, extErr := s.extendExistingClient(order.ChatId, order.PlanGb, order.Days, order.Id, order.TgName); extErr == nil && ok {
				createErr = nil
			}
		}
		if createErr != nil {
			return rollback(createErr)
		}
	}
	if needRestart {
		var xrayService XrayService
		xrayService.SetToNeedRestart()
	}
	order.Status = orderApproved
	order.ClientEmail = email
	order.LineCount = len(inbounds) // 记下开通时的线路数，撤销按它均分扣回
	order.HandledAt = time.Now().Unix()
	order.HandledBy = adminId
	if err := database.GetDB().Save(order).Error; err != nil {
		return rollback(err)
	}
	return order, nil
}

// shopClientRef 是「某入站里的某个 client」的引用，用于跨入站批量操作。
type shopClientRef struct {
	inbound *model.Inbound
	client  model.Client
}

// shopClientsByChatId 按 chatId 找到该用户跨入站的全部 client（email 去掉 -N 后缀后 == tg<chatId>）。
func (s *ShopService) shopClientsByChatId(chatId int64) ([]shopClientRef, error) {
	base := fmt.Sprintf("tg%d", chatId)
	db := database.GetDB()
	var inbounds []*model.Inbound
	if err := db.Model(model.Inbound{}).Find(&inbounds).Error; err != nil {
		return nil, err
	}
	var refs []shopClientRef
	var badLines []string
	for _, ib := range inbounds {
		clients, err := s.inboundService.GetClients(ib)
		if err != nil {
			// 静默跳过会让续费少加、撤销少扣，还让「新老买家」判定变形。
			// 记下来，最后一起报给调用方。
			badLines = append(badLines, fmt.Sprintf("#%d(%v)", ib.Id, err))
			continue
		}
		for _, c := range clients {
			if shopClientBaseEmail(c.Email) == base {
				refs = append(refs, shopClientRef{inbound: ib, client: c})
			}
		}
	}
	if len(badLines) > 0 {
		logger.Warning("[shop] 解析客户端时有 ", len(badLines), " 个入站读不出来：", strings.Join(badLines, ", "))
	}
	return refs, nil
}

// extendExistingClient 在已有客户端上叠加流量与时长（同一买家续费/加量，订阅链接不变）。
// 多线路时按 chatId 找到全部 client 逐条叠加：流量按「实际线路数 len(refs)」均分，
// 到期时间每条统一往后推。续费总叠加量恒等于本单 gb，与投放入站数无关。
func (s *ShopService) extendExistingClient(chatId int64, gb int, days int, orderId int, tgName string) (bool, error) {
	refs, err := s.shopClientsByChatId(chatId)
	if err != nil || len(refs) == 0 {
		return false, fmt.Errorf("client not found")
	}
	perLine := perLineBytes(gb, len(refs))
	nowMs := time.Now().UnixMilli()
	needRestart := false
	skipped := 0
	for _, ref := range refs {
		// 幂等保护：备注里已经有本单号，说明这条线路已经加过这次额度了。
		// 补偿重试（建号部分成功 → 回落叠加）和重复回调都会走到这里，去重晚了就是白送额度。
		if clientHasOrderTag(ref.client.Comment, orderId) {
			skipped++
			continue
		}
		client := ref.client
		base := client.ExpiryTime
		if base < nowMs {
			base = nowMs
		}
		client.ExpiryTime = base + int64(days)*msPerDay
		client.TotalGB += perLine
		client.Enable = true
		// 续费也把备注刷成最新一单，方便认人
		if orderId > 0 {
			client.Comment = shopClientComment(orderId, tgName, client.TgID)
		}

		bs, err := json.Marshal(client)
		if err != nil {
			return false, err
		}
		stub := &model.Inbound{
			Id:       ref.inbound.Id,
			Settings: fmt.Sprintf(`{"clients":[%s]}`, string(bs)),
		}

		// UpdateInboundClient 按协议需要不同的客户端标识
		var clientId string
		switch ref.inbound.Protocol {
		case "trojan":
			clientId = client.Password
		case "shadowsocks":
			clientId = client.Email
		case "hysteria", "hysteria2":
			clientId = client.Auth
		default:
			clientId = client.ID
		}
		nr, err := s.inboundService.UpdateInboundClient(stub, clientId)
		if err != nil {
			return false, err
		}
		if nr {
			needRestart = true
		}
	}
	if needRestart {
		var xrayService XrayService
		xrayService.SetToNeedRestart()
	}
	if skipped > 0 {
		logger.Warning("[shop] 订单 #", orderId, " 有 ", skipped, " 条线路已经加过额度，本次跳过（避免重复叠加）")
	}
	return true, nil
}

// RejectOrder 拒绝订单。
func (s *ShopService) RejectOrder(id int, adminId int64, reason string) (*model.Order, error) {
	order, err := s.GetOrder(id)
	if err != nil {
		return nil, err
	}
	if order.Status != orderPending {
		return nil, fmt.Errorf("订单已处理过")
	}
	order.Status = orderRejected
	order.Remark = reason
	order.HandledAt = time.Now().Unix()
	order.HandledBy = adminId
	if err := database.GetDB().Save(order).Error; err != nil {
		return nil, err
	}
	return order, nil
}

// OrderText 把订单渲染成一段可读文字（给 telegram 用）。
func orderText(o *model.Order) string {
	txt := fmt.Sprintf("#%d｜%d GB｜%s（%d 天）｜¥%.2f\n买家：%s（%d）",
		o.Id, o.PlanGb, cycleLabel(o.Cycle), o.Days, o.Price, o.TgName, o.ChatId)
	if o.Remark != "" {
		txt += "\n支付方式：" + o.Remark
	}
	return txt
}

// PlanPriceText 生成「100 GB 月付 ¥10 / 季付 ¥27 / 年付 ¥96」这样的文案。
func planPriceText(p ShopPlan) string {
	var parts []string
	if p.Month > 0 {
		parts = append(parts, "月付 ¥"+formatPrice(p.Month))
	}
	if p.Quarter > 0 {
		parts = append(parts, "季付 ¥"+formatPrice(p.Quarter))
	}
	if p.Year > 0 {
		parts = append(parts, "年付 ¥"+formatPrice(p.Year))
	}
	return strings.Join(parts, " / ")
}

func formatPrice(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// ShopStats 经营看板数据。
type ShopStats struct {
	TodayRevenue float64         `json:"todayRevenue"`
	MonthRevenue float64         `json:"monthRevenue"`
	TotalRevenue float64         `json:"totalRevenue"`
	TodayOrders  int64           `json:"todayOrders"`
	MonthOrders  int64           `json:"monthOrders"`
	TotalOrders  int64           `json:"totalOrders"`
	Approved     int64           `json:"approved"`
	Pending      int64           `json:"pending"`
	Rejected     int64           `json:"rejected"`
	Buyers       int64           `json:"buyers"`
	Clients      int             `json:"clients"`
	UsedGB       float64         `json:"usedGb"`
	QuotaGB      float64         `json:"quotaGb"`
	Daily        []ShopDailyStat `json:"daily"`
}

// ShopDailyStat 某一天的经营数据。
type ShopDailyStat struct {
	Date    string  `json:"date"`
	Count   int64   `json:"count"`
	Revenue float64 `json:"revenue"`
}

// GetShopStats 汇总经营数据（只统计已开通的订单算收入，待确认单单独计数）。
func (s *ShopService) GetShopStats() (*ShopStats, error) {
	db := database.GetDB()
	stats := &ShopStats{}

	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).Unix()

	type agg struct {
		Cnt int64
		Sum float64
	}
	var a agg

	// 累计
	db.Model(&model.Order{}).Where("status = ?", orderApproved).
		Select("count(*) as cnt, coalesce(sum(price),0) as sum").Scan(&a)
	stats.Approved, stats.TotalRevenue = a.Cnt, a.Sum
	db.Model(&model.Order{}).Count(&stats.TotalOrders)
	db.Model(&model.Order{}).Where("status = ?", orderPending).Count(&stats.Pending)
	db.Model(&model.Order{}).Where("status = ?", orderRejected).Count(&stats.Rejected)

	// 今天
	a = agg{}
	db.Model(&model.Order{}).Where("status = ? AND created_at >= ?", orderApproved, todayStart).
		Select("count(*) as cnt, coalesce(sum(price),0) as sum").Scan(&a)
	stats.TodayOrders, stats.TodayRevenue = a.Cnt, a.Sum

	// 本月
	a = agg{}
	db.Model(&model.Order{}).Where("status = ? AND created_at >= ?", orderApproved, monthStart).
		Select("count(*) as cnt, coalesce(sum(price),0) as sum").Scan(&a)
	stats.MonthOrders, stats.MonthRevenue = a.Cnt, a.Sum

	// 买家数（去重 chat_id）
	db.Model(&model.Order{}).Where("status = ?", orderApproved).
		Distinct("chat_id").Count(&stats.Buyers)

	// 最近 7 天
	for i := 6; i >= 0; i-- {
		day := now.AddDate(0, 0, -i)
		start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location()).Unix()
		end := start + 86400
		a = agg{}
		db.Model(&model.Order{}).Where("status = ? AND created_at >= ? AND created_at < ?", orderApproved, start, end).
			Select("count(*) as cnt, coalesce(sum(price),0) as sum").Scan(&a)
		stats.Daily = append(stats.Daily, ShopDailyStat{
			Date:    day.Format("01-02"),
			Count:   a.Cnt,
			Revenue: a.Sum,
		})
	}

	// 店铺入站里的客户端用量
	inboundID := s.GetShopInboundID()
	if inboundID > 0 {
		type usage struct {
			Cnt   int
			Used  int64
			Total int64
		}
		var u usage
		db.Table("client_traffics").
			Where("inbound_id = ? AND email LIKE ?", inboundID, "tg%").
			Select("count(*) as cnt, coalesce(sum(up+down),0) as used, coalesce(sum(total),0) as total").
			Scan(&u)
		stats.Clients = u.Cnt
		stats.UsedGB = float64(u.Used) / 1073741824
		stats.QuotaGB = float64(u.Total) / 1073741824
	}

	return stats, nil
}

// ListOrdersForPanel 面板用：最近 N 条订单。
func (s *ShopService) ListOrdersForPanel(limit int) ([]model.Order, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var orders []model.Order
	err := database.GetDB().Order("id desc").Limit(limit).Find(&orders).Error
	return orders, err
}

// orderRevoked 是「已撤销」状态：误点确认后可以撤回。
const orderRevoked = "revoked"

// orderExpired 是「超时没付款、自动关闭」的状态。
const orderExpired = "expired"

// bytesPerGB 是 1GB 的字节数，撤销时用来换算流量。
const bytesPerGB = int64(1024) * 1024 * 1024

// msPerDay 是一天的毫秒数。
const msPerDay = int64(24) * 60 * 60 * 1000

// perLineBytes 把本单 gb 均分到 n 条线路，返回每条线路应得的字节数。
// 建号与续费共用，保证两条路径的均分口径一致。
func perLineBytes(gb int, n int) int64 {
	if n <= 0 {
		n = 1
	}
	return int64(gb) * bytesPerGB / int64(n)
}

// revokeLineTotal 撤销时从 cur 里精确扣回 perLine 字节，得到新的总配额。
//
// 设计原则：
//  1. 只扣回「这一单」这一条线路分摊到的额度，买家历史订单额度一分都不少；
//  2. 这一单已经用掉的流量收不回来：总配额不允许低于已用量 used；
//  3. totalGB 等于 0 表示「不限流量」，最低只能给 1 字节。
func revokeLineTotal(cur, perLine, used int64) int64 {
	newTotal := cur - perLine
	if newTotal < 0 {
		newTotal = 0
	}
	if newTotal < used {
		newTotal = used
	}
	if newTotal <= 0 {
		newTotal = 1
	}
	return newTotal
}

// revokeLineExpiry 撤销时把到期时间往前扣 days 天，最多扣到 nowMs（立刻到期）。
func revokeLineExpiry(expiry int64, days int, nowMs int64) int64 {
	newExpiry := expiry - int64(days)*msPerDay
	if newExpiry < nowMs {
		newExpiry = nowMs
	}
	return newExpiry
}

// revokeShouldDisable 判断扣回后是否应停用：剩余额度被扣净（等于已用量）或已到期。
func revokeShouldDisable(newTotal, used, newExpiry, nowMs int64) bool {
	return newTotal <= used || newExpiry <= nowMs
}

// RevokeOrder 撤销一笔已开通的订单：对称于建号/续费的叠加量，对每条线路精确扣回本单额度，
// 并把订单标记为 revoked。用于「买家其实没付款，管理员误点了确认」的场景。
// 扣回后仍保留历史订单额度；只有「扣净到已用量」或「已到期」的线路才停用，其余继续可用。
func (s *ShopService) RevokeOrder(id int, adminId int64) (*model.Order, error) {
	order, err := s.GetOrder(id)
	if err != nil {
		return nil, err
	}
	if order.Status != orderApproved {
		return nil, fmt.Errorf("只有已开通的订单可以撤销")
	}

	summary := "该订单没有开通客户端，只更新订单状态"
	// 按 chatId 找到该用户全部线路，逐条精确扣回本单额度。
	refs, rerr := s.shopClientsByChatId(order.ChatId)
	if rerr != nil || len(refs) == 0 {
		summary = "客户端已不存在，只更新订单状态"
	} else {
		nowMs := time.Now().UnixMilli()
		// 用下单时记录的线路数做均分基数；老订单没有这个字段时才回退到当前线路数。
		lineCount := order.LineCount
		if lineCount <= 0 {
			lineCount = len(refs)
		}
		perLine := perLineBytes(order.PlanGb, lineCount)
		needRestart := false
		disabled := 0
		for _, ref := range refs {
			client := ref.client
			used := int64(0)
			if tal, _, err := s.inboundService.GetClientByEmail(client.Email); err == nil && tal != nil {
				used = tal.Up + tal.Down
			}
			newTotal := revokeLineTotal(client.TotalGB, perLine, used)
			newExpiry := revokeLineExpiry(client.ExpiryTime, order.Days, nowMs)

			disable := revokeShouldDisable(newTotal, used, newExpiry, nowMs)
			client.TotalGB = newTotal
			client.ExpiryTime = newExpiry
			client.Enable = !disable
			if disable {
				disabled++
			}

			bs, merr := json.Marshal(client)
			if merr != nil {
				return nil, merr
			}
			stub := &model.Inbound{
				Id:       ref.inbound.Id,
				Settings: fmt.Sprintf(`{"clients":[%s]}`, string(bs)),
			}
			var clientId string
			switch ref.inbound.Protocol {
			case "trojan":
				clientId = client.Password
			case "shadowsocks":
				clientId = client.Email
			case "hysteria", "hysteria2":
				clientId = client.Auth
			default:
				clientId = client.ID
			}
			if nr, uerr := s.inboundService.UpdateInboundClient(stub, clientId); uerr != nil {
				return nil, fmt.Errorf("扣回流量失败: %v", uerr)
			} else if nr {
				needRestart = true
			}
		}
		if needRestart {
			var xrayService XrayService
			xrayService.SetToNeedRestart()
		}
		summary = fmt.Sprintf("扣回 %dGB/%d 天（%d 条线路，停用 %d 条）", order.PlanGb, order.Days, len(refs), disabled)
	}

	order.Status = orderRevoked
	order.HandledAt = time.Now().Unix()
	order.HandledBy = adminId
	order.Remark = summary
	if err := database.GetDB().Save(order).Error; err != nil {
		return nil, err
	}
	return order, nil
}

// humanBytes 把字节数变成 12.3GB 这样的可读文本。
func humanBytes(n int64) string {
	if n <= 0 {
		return "0GB"
	}
	switch {
	case n >= bytesPerGB:
		return fmt.Sprintf("%.1fGB", float64(n)/float64(bytesPerGB))
	case n >= 1024*1024:
		return fmt.Sprintf("%.1fMB", float64(n)/float64(1024*1024))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

// ---- BufPay 自动到账 ----

// GetPayMode 返回收款模式：manual（人工确认）/ auto（BufPay 自动到账）。
func (s *ShopService) GetPayMode() string {
	mode, err := s.settingService.getString("shopPayMode")
	if err != nil || mode == "" {
		return "manual"
	}
	return mode
}

// GetBufAid 返回 BufPay 应用 aid。
func (s *ShopService) GetBufAid() string {
	aid, _ := s.settingService.getString("shopBufAid")
	return strings.TrimSpace(aid)
}

// GetBufSecret 返回 BufPay 应用 secret。
func (s *ShopService) GetBufSecret() string {
	secret, _ := s.settingService.getString("shopBufSecret")
	return strings.TrimSpace(secret)
}

// GetNotifyURL 拼出 BufPay 回调地址（必须是公网可访问的地址）。
// GetSelfPayNotifyURL 自建第四方收款用的回调地址（路径和 BufPay 不同）。
func (s *ShopService) GetSelfPayNotifyURL() string {
	u := s.GetNotifyURL()
	return strings.Replace(u, "/panel/api/shop/bufpay/notify", "/panel/api/shop/selfpay/notify", 1)
}

func (s *ShopService) GetNotifyURL() string {
	domain, _ := s.settingService.GetWebDomain()
	domain = strings.TrimSpace(domain)
	if domain == "" {
		domain, _ = s.settingService.GetSubDomain()
		domain = strings.TrimSpace(domain)
	}
	port, _ := s.settingService.GetPort()
	basePath, _ := s.settingService.GetBasePath()
	if domain == "" {
		return ""
	}
	// 去掉协议前缀和端口，统一重建
	domain = strings.TrimPrefix(domain, "https://")
	domain = strings.TrimPrefix(domain, "http://")
	if i := strings.Index(domain, ":"); i > 0 {
		domain = domain[:i]
	}
	if !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	basePath = strings.TrimSuffix(basePath, "/")

	// 如果开了回调兜底端口（默认 80），优先用它：
	// 部分支付平台的回调服务器只肯往 80/443 发，非标准端口根本连不上。
	if httpPort := s.notifyHTTPPort(); httpPort > 0 {
		hostPort := domain
		if httpPort != 80 {
			hostPort = fmt.Sprintf("%s:%d", domain, httpPort)
		}
		return fmt.Sprintf("http://%s%s/panel/api/shop/bufpay/notify", hostPort, basePath)
	}

	return fmt.Sprintf("https://%s:%d%s/panel/api/shop/bufpay/notify", domain, port, basePath)
}

// notifyHTTPPort 返回回调兜底端口（0 表示关闭）。
func (s *ShopService) notifyHTTPPort() int {
	v, err := s.settingService.getString("shopNotifyHTTPPort")
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 || n > 65535 {
		return 0
	}
	return n
}

// GetNotifyHTTPPort 供 Web 层启动纯 HTTP 回调入口使用。
func (s *ShopService) GetNotifyHTTPPort() int {
	return s.notifyHTTPPort()
}

// VerifyBufPayNotify 校验 BufPay 回调（签名 + 金额），返回对应订单。
func (s *ShopService) VerifyBufPayNotify(aoid, orderId, orderUid, price, payPrice, sign string) (*model.Order, error) {
	var buf BufPayService
	secret := s.GetBufSecret()
	if !buf.VerifyNotify(secret, aoid, orderId, orderUid, price, payPrice, sign) {
		// 排障：把几种候选签名都算一遍，看 BufPay 到底用什么规则
		logger.Warning("[bufpay] 验签明细 ", buf.DiagnoseBufPaySign(secret, aoid, orderId, orderUid, price, payPrice, sign))
		return nil, fmt.Errorf("签名校验失败")
	}
	// BufPay 回调里的 order_id 是我们下单时传的 "xxui-13" 这种带前缀的字符串，
	// 这里必须先把前缀/非数字去掉再转 int —— 之前直接 Atoi 导致回调全部失败，
	// 只能靠 20 秒轮询补开（表现为 BufPay 后台「已支付(通知失败)」）。
	id, err := ParseShopOrderID(orderId)
	if err != nil {
		return nil, err
	}
	order, err := s.GetOrder(id)
	if err != nil {
		return nil, fmt.Errorf("没找到订单 #%s", orderId)
	}
	if !PriceEqual(NormalizePrice(order.Price), payPrice) {
		return nil, fmt.Errorf("金额不符：订单 ¥%s，实付 ¥%s", NormalizePrice(order.Price), payPrice)
	}
	// 订单已经绑定过 BufPay 单号时，回调的 aoid 必须对得上：
	// 否则拿到任意一笔「金额相同」的真实支付回调，就能把它安到别人未付款的订单上。
	// aoid 为空的订单（静态码/手工单）跳过这项校验。
	if order.Aoid != "" && aoid != "" && !strings.EqualFold(order.Aoid, aoid) {
		return nil, fmt.Errorf("订单号不匹配：订单绑定的支付单号是 %s，回调是 %s", order.Aoid, aoid)
	}
	return order, nil
}

// ParseShopOrderID 把 BufPay 回调里的 "xxui-13" 这类订单号剥成数字 id。
//
// 下单时传的是 "xxui-<id>"，回调也原样带回。直接 Atoi 会永远失败，
// 所以面板、支付回调、对账三处统一走这里，不要再各写一份。
//
// 只剥固定前缀，剩下必须全是数字：早先用「最后一个 - 之后的部分」解析，
// 会让 "-5"、"xxui--5" 这类畸形输入被读成 5。
func ParseShopOrderID(raw string) (int, error) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "xxui-")
	if s == "" {
		return 0, fmt.Errorf("订单号异常: %s", raw)
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("订单号异常: %s", raw)
		}
	}
	id, err := strconv.Atoi(s)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("订单号异常: %s", raw)
	}
	return id, nil
}

// AbandonPendingOrder 作废一笔还没付款的订单（支付通道异常时用），
// 不删除记录，标记为 rejected 并写明原因，方便以后对账。
func (s *ShopService) AbandonPendingOrder(id int, reason string) error {
	order, err := s.GetOrder(id)
	if err != nil {
		return err
	}
	if order.Status != orderPending {
		return fmt.Errorf("订单已处理过")
	}
	order.Status = orderRejected
	order.Remark = reason
	order.HandledAt = time.Now().Unix()
	return database.GetDB().Save(order).Error
}

var shopReminderMu sync.Mutex
var shopRemindedAt = map[int]int64{}

// RemindPendingOrders 对长时间没人处理的待确认订单，再提醒一次管理员。
// 每笔订单最多每 30 分钟提醒一次，避免刷屏。
func (s *ShopService) RemindPendingOrders(bot *Tgbot) {
	if bot == nil {
		return
	}
	now := time.Now().Unix()
	orders := make([]*model.Order, 0)
	err := database.GetDB().
		Where("status = ? AND created_at < ?", orderPending, now-15*60).
		Order("created_at asc").
		Limit(20).
		Find(&orders).Error
	if err != nil || len(orders) == 0 {
		return
	}

	shopReminderMu.Lock()
	defer shopReminderMu.Unlock()

	for _, o := range orders {
		if last, ok := shopRemindedAt[o.Id]; ok && now-last < 30*60 {
			continue
		}
		shopRemindedAt[o.Id] = now
		waitMin := (now - o.CreatedAt) / 60
		kb := tu.InlineKeyboard(
			tu.InlineKeyboardRow(
				tu.InlineKeyboardButton("✅ 确认到账并开通").WithCallbackData(fmt.Sprintf("shop_ok %d", o.Id)),
				tu.InlineKeyboardButton("❌ 拒绝").WithCallbackData(fmt.Sprintf("shop_no %d", o.Id)),
			),
		)
		bot.SendMsgToTgbotAdmins(fmt.Sprintf(
			"⏰ <b>订单 #%d 还在等你确认</b>（已等 %d 分钟）\n\n%s\n\n"+
				"如果买家其实没付，点「拒绝」就行，他那边会收到说明；买家也可以自己取消。",
			o.Id, waitMin, orderText(o)), kb)
	}
}

var shopHealthMu sync.Mutex
var shopHealthLastWarn int64

// CheckShopHealth 检查店铺配置是否还能用（投放的入站是否还在），
// 有问题就提醒管理员。每小时最多提醒一次，避免刷屏。
func (s *ShopService) CheckShopHealth(bot *Tgbot) {
	if bot == nil {
		return
	}
	enable, err := s.settingService.GetShopEnable()
	if err != nil || !enable {
		return
	}
	inboundId := s.GetShopInboundID()
	var problem string
	switch {
	case inboundId <= 0:
		problem = "还没有选择投放的入站"
	default:
		if _, err := s.inboundService.GetInbound(inboundId); err != nil {
			problem = fmt.Sprintf("投放的入站 #%d 已经不存在了（可能被删掉了）", inboundId)
		}
	}
	if problem == "" {
		return
	}

	shopHealthMu.Lock()
	defer shopHealthMu.Unlock()
	now := time.Now().Unix()
	if now-shopHealthLastWarn < 3600 {
		return
	}
	shopHealthLastWarn = now
	bot.SendMsgToTgbotAdmins(fmt.Sprintf(
		"⚠️ <b>流量商店现在无法开通</b>\n\n%s。\n\n"+
			"买家还能看到套餐，但付款后开通会失败。\n"+
			"请到面板「设置 → 流量商店 → 基础设置」重新选择投放设备。", problem))
}

// ShopReady 判断店铺现在能不能正常卖（投放的入站还在不在）。
// 返回 false 时不要收钱，避免买家付了款却开不了号。
func (s *ShopService) ShopReady() (bool, string) {
	inboundId := s.GetShopInboundID()
	if inboundId <= 0 {
		return false, "管理员还没设置投放设备"
	}
	if _, err := s.inboundService.GetInbound(inboundId); err != nil {
		return false, fmt.Sprintf("投放的入站 #%d 已经不存在了", inboundId)
	}
	return true, ""
}

var shopBrokenMu sync.Mutex
var shopBrokenLastWarn int64

// WarnShopBroken 店铺不可用时提醒管理员，10 分钟内最多一次，避免买家狂点刷屏。
func (s *ShopService) WarnShopBroken(reason string) {
	shopBrokenMu.Lock()
	defer shopBrokenMu.Unlock()
	now := time.Now().Unix()
	if now-shopBrokenLastWarn < 600 {
		return
	}
	shopBrokenLastWarn = now
	var bot Tgbot
	bot.NewTgbot().SendMsgToTgbotAdmins("⚠️ <b>流量商店当前不可用</b>\n\n" + reason +
		"\n\n请到面板「设置 → 流量商店 → 基础设置」重新选择投放设备。买家已被拦下，没有产生扣款。")
}

// ClearOrders 清空全部订单记录（自测数据 / 重新开张时用）。
// 只删 orders 表，不动入站里的客户端。
func (s *ShopService) ClearOrders() (int64, error) {
	db := database.GetDB()
	var total int64
	if err := db.Model(&model.Order{}).Count(&total).Error; err != nil {
		return 0, err
	}
	if err := db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Order{}).Error; err != nil {
		return 0, err
	}
	// 不动 sqlite_sequence：订单号一旦回收，历史备注（「bot订单#7」）、
	// 支付平台账单、买家手里的旧回执全会指向一笔新单，对账时无法分辨。
	// 订单号只增不减，清空订单不影响它的连续性。
	return total, nil
}

var shopPingMu sync.Mutex
var shopPingAt = map[int]int64{}

// PingAdminsAboutPendingOrder 买家点「付好了，查一下」但订单还没开通时，
// 给管理员推一条带一键开通按钮的消息（每单 10 分钟最多一次）。
func (s *ShopService) PingAdminsAboutPendingOrder(order *model.Order) {
	if order == nil {
		return
	}
	shopPingMu.Lock()
	now := time.Now().Unix()
	last, seen := shopPingAt[order.Id]
	if seen && now-last < 600 {
		shopPingMu.Unlock()
		return
	}
	shopPingAt[order.Id] = now
	shopPingMu.Unlock()

	var bot Tgbot
	bot.PingAdminsPendingOrder(order)
}

// SaveOrderAoid 记录 BufPay 的订单号，便于主动查单对账。
func (s *ShopService) SaveOrderAoid(id int, aoid string) error {
	return database.GetDB().Model(&model.Order{}).Where("id = ?", id).
		Update("aoid", strings.TrimSpace(aoid)).Error
}

// ReconcilePendingOrders 主动向 BufPay 查单：已经付了款但回调没送到的订单，
// 在这里自动补开通。每单查一次，不依赖 BufPay 的回调（回调经常丢）。
//
// 除了「待确认」，也会复查最近 24 小时「已超时关闭」的订单：
// 万一买家在关单后才付款，钱真到了就得给人家开通。
func (s *ShopService) ReconcilePendingOrders(bot *Tgbot) {
	if bot == nil {
		return
	}
	// 先自愈：上一轮开通若被重启/panic 打断，订单会卡在 approving 出不来。
	// 放在 payMode 判断之前——手工模式下同样需要清理。
	s.recoverStuckApproving(5 * time.Minute)

	if s.GetPayMode() != "auto" {
		return
	}
	orders := make([]*model.Order, 0)
	err := database.GetDB().
		Where("status IN (?, ?, ?) AND aoid <> '' AND created_at > ?", orderPending, orderExpired, orderReview, time.Now().Unix()-24*3600).
		Order("id asc").Limit(20).Find(&orders).Error
	if err != nil || len(orders) == 0 {
		return
	}

	var buf BufPayService
	var self SelfPayService
	selfCfg := s.GetSelfPayConfig()
	provider := s.PayProvider()
	for _, o := range orders {
		var status string
		var qerr error
		if provider == "selfpay" {
			var paid bool
			paid, status, qerr = self.Query(selfCfg, "xxui-"+itoa(o.Id))
			if paid {
				status = "payed"
			}
		} else {
			status, qerr = buf.QueryOrder(o.Aoid)
		}
		if qerr != nil {
			s.noteQueryFailure(qerr)
			continue
		}
		s.noteQuerySuccess()
		if !IsPayedStatus(status) {
			continue
		}
		logger.Info("[shop] 主动查单发现订单 #", o.Id, " 已付款（", status, "），自动开通")
		bot.AutoApproveShopOrder(o.Id)
		_ = s.MarkOrderNote(o.Id, "BufPay 自动到账")
	}
}

// MarkOrderReview 把订单挂到「待人工核对」，不改开通状态，也不占买家名额。
func (s *ShopService) MarkOrderReview(id int) error {
	if id <= 0 {
		return nil
	}
	return database.GetDB().Model(&model.Order{}).
		Where("id = ? AND status IN (?, ?, ?)", id, orderPending, orderExpired, orderReview).
		Updates(map[string]any{"status": orderReview, "remark": "买家称已付款，待人工核对"}).Error
}

// MarkOrderNote 改写订单的支付备注（面板手动确认 / 查单确认时用）。
func (s *ShopService) MarkOrderNote(id int, note string) error {
	if id <= 0 || strings.TrimSpace(note) == "" {
		return nil
	}
	return database.GetDB().Model(&model.Order{}).Where("id = ?", id).Update("remark", note).Error
}

// PendingTTL 返回未付款订单的自动关闭时长，默认 10 分钟（面板可调）。
func (s *ShopService) PendingTTL() time.Duration {
	v, err := s.settingService.getString("shopPendingTTL")
	if err != nil {
		return 10 * time.Minute
	}
	return parsePendingTTL(v)
}

// parsePendingTTL 把面板里填的分钟数解析成时长，非法值回落到 10 分钟。
func parsePendingTTL(raw string) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 || n > 240 {
		return 10 * time.Minute
	}
	return time.Duration(n) * time.Minute
}

// ExpirePendingOrder 关掉一笔超时未付款的订单，释放「每人只能有 1 个待确认订单」的名额。
func (s *ShopService) ExpirePendingOrder(id int) error {
	return database.GetDB().Model(&model.Order{}).
		Where("id = ? AND status = ?", id, orderPending).
		Updates(map[string]any{
			"status":     orderReview,
			"remark":     "超时未收到到账，待人工核对",
			"handled_at": time.Now().Unix(),
		}).Error
}

// ExpireStalePendingOrders 把超过 TTL 还没付款的 BufPay 订单自动关闭。
// 关之前一定先查一次单：万一人家刚好付了，就直接开通 —— 绝不能把付了钱的单作废。
func (s *ShopService) ExpireStalePendingOrders(bot *Tgbot) {
	if bot == nil || s.GetPayMode() != "auto" {
		return
	}
	ttl := s.PendingTTL()
	deadline := time.Now().Add(-ttl).Unix()
	orders := make([]*model.Order, 0)
	err := database.GetDB().
		Where("status = ? AND aoid <> '' AND created_at < ?", orderPending, deadline).
		Order("id asc").Limit(20).Find(&orders).Error
	if err != nil || len(orders) == 0 {
		return
	}

	var buf BufPayService
	var self2 SelfPayService
	selfCfg2 := s.GetSelfPayConfig()
	provider2 := s.PayProvider()
	for _, o := range orders {
		var status string
		var qerr error
		if provider2 == "selfpay" {
			var paid bool
			paid, status, qerr = self2.Query(selfCfg2, "xxui-"+itoa(o.Id))
			if paid {
				status = "payed"
			}
		} else {
			status, qerr = buf.QueryOrder(o.Aoid)
		}
		if qerr != nil {
			// 查不到就别乱关，下一轮再试
			s.noteQueryFailure(qerr)
			continue
		}
		s.noteQuerySuccess()
		if IsPayedStatus(status) {
			logger.Info("[shop] 超时单 #", o.Id, " 其实已付款（", status, "），直接开通")
			bot.AutoApproveShopOrder(o.Id)
			continue
		}
		if err := s.ExpirePendingOrder(o.Id); err != nil {
			logger.Warning("[shop] 关闭超时订单失败 #", o.Id, ": ", err)
			continue
		}
		logger.Info("[shop] 订单 #", o.Id, " 超过 ", ttl, " 未付款，已自动关闭")
		bot.NotifyShopOrderExpired(o)
		// 关单同时提醒管理员：BufPay 一直说没付，但买家可能真付了（扫了静态码 / BufPay 挂机掉线）。
		// 面板里一键「确认到账」就能补开。
		s.PingAdminsAboutPendingOrder(o)
	}
}

// 查单连续失败计数：BufPay 抽风时能及时告诉管理员，而不是让订单一直卡着。
var (
	shopQueryMu      sync.Mutex
	shopQueryFails   int
	shopQueryLastErr string
)

func (s *ShopService) noteQueryFailure(err error) {
	shopQueryMu.Lock()
	shopQueryFails++
	n := shopQueryFails
	if err != nil {
		shopQueryLastErr = err.Error()
	}
	last := shopQueryLastErr
	shopQueryMu.Unlock()

	logger.Debugf("[shop] 查单失败（连续 %d 次）: %s", n, last)
	if n == 5 && last != "" {
		s.WarnShopBroken("BufPay 查单连续失败 5 次（订单可能开通不了）：" + last)
	}
}

func (s *ShopService) noteQuerySuccess() {
	shopQueryMu.Lock()
	shopQueryFails = 0
	shopQueryLastErr = ""
	shopQueryMu.Unlock()
}

// GetOrderByAoid 按 BufPay 的订单号查本地订单。
func (s *ShopService) GetOrderByAoid(aoid string) (*model.Order, error) {
	aoid = strings.TrimSpace(aoid)
	if aoid == "" {
		return nil, fmt.Errorf("aoid 为空")
	}
	order := &model.Order{}
	if err := database.GetDB().Where("aoid = ?", aoid).First(order).Error; err != nil {
		return nil, err
	}
	return order, nil
}

// TestBufPayConnection 用给定的 aid/secret 做一次真实探测：
// 先看网络能不能到 BufPay，再试着下一笔 0.01 元的测试单，验证签名/额度/二维码是否正常。
func (s *ShopService) TestBufPayConnection(aid, secret string) (map[string]string, error) {
	aid = strings.TrimSpace(aid)
	secret = strings.TrimSpace(secret)
	if aid == "" {
		aid = s.GetBufAid()
	}
	if secret == "" {
		secret = s.GetBufSecret()
	}
	if aid == "" || secret == "" {
		return nil, fmt.Errorf("请先填写应用 aid 和 app secret")
	}

	var buf BufPayService
	result := map[string]string{"aid": aid}

	// 第 1 步：网络连通性（查一个不存在的单，正常会返回 not_exist）
	if _, err := buf.QueryOrder("00000000000000000000000000000000"); err != nil {
		return nil, fmt.Errorf("连不上 BufPay：%v（先检查服务器 DNS 和出网）", err)
	}
	result["network"] = "ok"

	// 第 2 步：真实下单验证签名
	testId := fmt.Sprintf("xxui-test-%d", time.Now().Unix())
	pay, err := buf.CreatePayment(aid, secret, "连接测试", "alipay", "0.01", testId, "0", s.GetNotifyURL())
	if err != nil {
		return nil, fmt.Errorf("下单失败：%v", err)
	}
	result["order"] = testId
	result["aoid"] = pay.Aoid
	if pay.QrImg != "" || pay.Qr != "" {
		result["qr"] = "ok"
	} else {
		result["qr"] = "missing"
	}
	return result, nil
}

// itoa 把订单号转字符串（自建收款用 out_trade_no 标识）
func itoa(v int) string {
	return strconv.Itoa(v)
}
