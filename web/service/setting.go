package service

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/XiaSummer740/XX-UI/database"
	"github.com/XiaSummer740/XX-UI/database/model"
	"github.com/XiaSummer740/XX-UI/logger"
	"github.com/XiaSummer740/XX-UI/util/common"
	"github.com/XiaSummer740/XX-UI/util/random"
	"github.com/XiaSummer740/XX-UI/util/reflect_util"
	"github.com/XiaSummer740/XX-UI/web/entity"
	"github.com/XiaSummer740/XX-UI/xray"
)

//go:embed config.json
var xrayTemplateConfig string

// validResetMethods 合法的流量重置策略，供 UpdateAllSetting 做取值校验，
// 避免空值/拼错的值落库后导致「新建入站自动带入默认」静默失效。
var validResetMethods = map[string]bool{
	"never":       true,
	"hourly":      true,
	"daily":       true,
	"weekly":      true,
	"monthly":     true,
	"custom_date": true,
}

var defaultValueMap = map[string]string{
	"xrayTemplateConfig":          xrayTemplateConfig,
	"webListen":                   "",
	"webDomain":                   "",
	"webPort":                     "2053",
	"webCertFile":                 "",
	"webKeyFile":                  "",
	"secret":                      random.Seq(32),
	"webBasePath":                 "/",
	"sessionMaxAge":               "360",
	"pageSize":                    "25",
	"expireDiff":                  "0",
	"trafficDiff":                 "0",
	"remarkModel":                 "-ieo",
	"timeLocation":                "Local",
	"tgBotEnable":                 "false",
	"tgBotToken":                  "",
	"tgBotProxy":                  "",
	"tgBotAPIServer":              "",
	"tgBotChatId":                 "",
	"tgRunTime":                   "@daily",
	"tgBotBackup":                 "false",
	"tgBotLoginNotify":            "true",
	"tgCpu":                       "80",
	"tgLang":                      "en-US",
	"twoFactorEnable":             "false",
	"twoFactorToken":              "",
	"subEnable":                   "true",
	"subJsonEnable":               "false",
	"subTitle":                    "",
	"subSupportUrl":               "",
	"subProfileUrl":               "",
	"subAnnounce":                 "",
	"subEnableRouting":            "true",
	"subRoutingRules":             "",
	"subListen":                   "",
	"subPort":                     "2096",
	"subPath":                     "/sub/",
	"subDomain":                   "",
	"subCertFile":                 "",
	"subKeyFile":                  "",
	"subUpdates":                  "12",
	"subEncrypt":                  "true",
	"subShowInfo":                 "true",
	"subURI":                      "",
	"subJsonPath":                 "/json/",
	"subJsonURI":                  "",
	"subClashEnable":              "true",
	"subClashPath":                "/clash/",
	"subClashURI":                 "",
	"subJsonFragment":             "",
	"subJsonNoises":               "",
	"subJsonMux":                  "",
	"subJsonRules":                "",
	"datepicker":                  "gregorian",
	"warp":                        "",
	"nord":                        "",
	"externalTrafficInformEnable": "false",
	"externalTrafficInformURI":    "",
	"xrayOutboundTestUrl":         "https://www.google.com/generate_204",

	// LDAP defaults
	"ldapEnable":       "false",
	"ldapHost":         "",
	"ldapPort":         "389",
	"ldapUseTLS":       "false",
	"ldapBindDN":       "",
	"ldapPassword":     "",
	"ldapBaseDN":       "",
	"ldapUserFilter":   "(objectClass=person)",
	"ldapUserAttr":     "mail",
	"ldapVlessField":   "vless_enabled",
	"ldapSyncCron":     "@every 1m",
	"ldapFlagField":    "",
	"ldapTruthyValues": "true,1,yes,on",
	"ldapInvertFlag":   "false",
	"ldapInboundTags":  "",
	"ldapAutoCreate":   "false",

	// VPS info defaults
	"vpsName":         "",
	"vpsIP":           "",
	"vpsLocation":     "",
	"vpsSpecs":        "",
	"vpsPurchaseDate": "",
	"vpsNodeInfo":     "",
	"vpsNotes":        "",

	"vpsQuotaGB": "0",

	"vpsQuotaNotify": "80,95",

	"vpsQuotaNotified": "",

	// 三网延迟监测
	"latencyEnable":        "true",
	"latencyInterval":      "5",
	"latencyIntervalSec":   "300",
	"latencyRetentionDays": "30",
	"latencyTargets":       "",

	"subGuardEnable": "false",

	"shopEnable": "false",

	"shopPlans": "",

	"shopPayNote": "扫码付款后点「我已付款」，我确认到账后会自动开通。",

	"shopQrUrl": "",

	"shopQrUrl2": "",

	"shopPayMode":   "manual",
	"shopBufAid":    "",
	"shopBufSecret": "",

	"shopNotifyHTTPPort": "0",

	"shopPendingTTL": "3",

	"shopUsageNotify": "true",

	"mailBackupEnable": "false",

	"mailBackupTo": "",

	"mailSMTPHost": "",

	"mailSMTPPort": "465",

	"mailSMTPUser": "",

	"mailSMTPPass": "",

	"mailSMTPFrom": "",

	"mailSMTPInsecure": "false",

	"mailBackupCompress": "false",

	"mailBackupEveryDays": "1",

	"shopInboundId": "0",

	// 多线路投放：JSON 数组字符串。空数组表示只走上面的旧单入站配置。
	"shopInboundIds": "[]",

	"shopDailyLimit": "3",

	"shopLimitIp": "2",

	"subGuardStrictUA": "false",

	"subGuardRPM": "30",

	"subGuardBlockMin": "30",

	"ldapAutoDelete":        "false",
	"ldapDefaultTotalGB":    "0",
	"ldapDefaultExpiryDays": "0",
	"ldapDefaultLimitIP":    "0",

	// Traffic reset defaults
	"defaultResetMethod": "never",
	"defaultResetDay":    "1",

	// Database backup defaults
	"dbBackupEnable":    "false",
	"dbBackupPath":      "/etc/x-ui/backups/",
	"dbBackupRetention": "30",

	// Xray periodic restart defaults
	"xrayRestartEnable": "false",
	"xrayRestartCron":   "@every 6h",

	// URI randomization defaults
	"uriRandomizeEnable": "false",

	// Remote API access
	"apiKey": "",
}

// SettingService provides business logic for application settings management.
// It handles configuration storage, retrieval, and validation for all system settings.
type SettingService struct{}

func (s *SettingService) GetDefaultJSONConfig() (any, error) {
	var jsonData any
	err := json.Unmarshal([]byte(xrayTemplateConfig), &jsonData)
	if err != nil {
		return nil, err
	}
	return jsonData, nil
}

func (s *SettingService) GetAllSetting() (*entity.AllSetting, error) {
	db := database.GetDB()
	settings := make([]*model.Setting, 0)
	err := db.Model(model.Setting{}).Not("key = ?", "xrayTemplateConfig").Find(&settings).Error
	if err != nil {
		return nil, err
	}
	allSetting := &entity.AllSetting{}
	t := reflect.TypeFor[entity.AllSetting]()
	v := reflect.ValueOf(allSetting).Elem()
	fields := reflect_util.GetFields(t)

	setSetting := func(key, value string) (err error) {
		defer func() {
			panicErr := recover()
			if panicErr != nil {
				err = errors.New(fmt.Sprint(panicErr))
			}
		}()

		var found bool
		var field reflect.StructField
		for _, f := range fields {
			if f.Tag.Get("json") == key {
				field = f
				found = true
				break
			}
		}

		if !found {
			// Some settings are automatically generated, no need to return to the front end to modify the user
			return nil
		}

		fieldV := v.FieldByName(field.Name)
		switch t := fieldV.Interface().(type) {
		case int:
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return err
			}
			fieldV.SetInt(n)
		case string:
			fieldV.SetString(value)
		case bool:
			fieldV.SetBool(value == "true")
		case []int:
			// 数组型配置（如 shopInboundIds）以 JSON 数组字符串存放
			ids := []int{}
			if strings.TrimSpace(value) != "" {
				if err := json.Unmarshal([]byte(value), &ids); err != nil {
					return err
				}
			}
			fieldV.Set(reflect.ValueOf(ids))
		default:
			return common.NewErrorf("unknown field %v type %v", key, t)
		}
		return
	}

	keyMap := map[string]bool{}
	for _, setting := range settings {
		err := setSetting(setting.Key, setting.Value)
		if err != nil {
			return nil, err
		}
		keyMap[setting.Key] = true
	}

	for key, value := range defaultValueMap {
		if keyMap[key] {
			continue
		}
		err := setSetting(key, value)
		if err != nil {
			return nil, err
		}
	}

	return allSetting, nil
}

func (s *SettingService) ResetSettings() error {
	db := database.GetDB()
	err := db.Where("1 = 1").Delete(model.Setting{}).Error
	if err != nil {
		return err
	}
	return db.Where("1 = 1").Delete(model.User{}).Error
}

func (s *SettingService) getSetting(key string) (*model.Setting, error) {
	db := database.GetDB()
	setting := &model.Setting{}
	err := db.Model(model.Setting{}).Where("key = ?", key).First(setting).Error
	if err != nil {
		return nil, err
	}
	return setting, nil
}

func (s *SettingService) saveSetting(key string, value string) error {
	setting, err := s.getSetting(key)
	db := database.GetDB()
	if database.IsNotFound(err) {
		return db.Create(&model.Setting{
			Key:   key,
			Value: value,
		}).Error
	} else if err != nil {
		return err
	}
	setting.Key = key
	setting.Value = value
	return db.Save(setting).Error
}

func (s *SettingService) getString(key string) (string, error) {
	setting, err := s.getSetting(key)
	if database.IsNotFound(err) {
		value, ok := defaultValueMap[key]
		if !ok {
			return "", common.NewErrorf("key <%v> not in defaultValueMap", key)
		}
		return value, nil
	} else if err != nil {
		return "", err
	}
	return setting.Value, nil
}

func (s *SettingService) setString(key string, value string) error {
	return s.saveSetting(key, value)
}

func (s *SettingService) getBool(key string) (bool, error) {
	str, err := s.getString(key)
	if err != nil {
		return false, err
	}
	return strconv.ParseBool(str)
}

func (s *SettingService) setBool(key string, value bool) error {
	return s.setString(key, strconv.FormatBool(value))
}

func (s *SettingService) getInt(key string) (int, error) {
	str, err := s.getString(key)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(str)
}

func (s *SettingService) setInt(key string, value int) error {
	return s.setString(key, strconv.Itoa(value))
}

func (s *SettingService) GetXrayConfigTemplate() (string, error) {
	return s.getString("xrayTemplateConfig")
}

func (s *SettingService) GetXrayOutboundTestUrl() (string, error) {
	return s.getString("xrayOutboundTestUrl")
}

func (s *SettingService) SetXrayOutboundTestUrl(url string) error {
	return s.setString("xrayOutboundTestUrl", url)
}

func (s *SettingService) GetListen() (string, error) {
	return s.getString("webListen")
}

func (s *SettingService) SetListen(ip string) error {
	return s.setString("webListen", ip)
}

func (s *SettingService) GetWebDomain() (string, error) {
	return s.getString("webDomain")
}

func (s *SettingService) GetTgBotToken() (string, error) {
	return s.getString("tgBotToken")
}

func (s *SettingService) SetTgBotToken(token string) error {
	return s.setString("tgBotToken", token)
}

func (s *SettingService) GetTgBotProxy() (string, error) {
	return s.getString("tgBotProxy")
}

func (s *SettingService) SetTgBotProxy(token string) error {
	return s.setString("tgBotProxy", token)
}

func (s *SettingService) GetTgBotAPIServer() (string, error) {
	return s.getString("tgBotAPIServer")
}

func (s *SettingService) SetTgBotAPIServer(token string) error {
	return s.setString("tgBotAPIServer", token)
}

func (s *SettingService) GetTgBotChatId() (string, error) {
	return s.getString("tgBotChatId")
}

func (s *SettingService) SetTgBotChatId(chatIds string) error {
	return s.setString("tgBotChatId", chatIds)
}

func (s *SettingService) GetTgbotEnabled() (bool, error) {
	return s.getBool("tgBotEnable")
}

func (s *SettingService) SetTgbotEnabled(value bool) error {
	return s.setBool("tgBotEnable", value)
}

func (s *SettingService) GetTgbotRuntime() (string, error) {
	return s.getString("tgRunTime")
}

func (s *SettingService) SetTgbotRuntime(time string) error {
	return s.setString("tgRunTime", time)
}

func (s *SettingService) GetTgBotBackup() (bool, error) {
	return s.getBool("tgBotBackup")
}

func (s *SettingService) GetTgBotLoginNotify() (bool, error) {
	return s.getBool("tgBotLoginNotify")
}

func (s *SettingService) GetTgCpu() (int, error) {
	return s.getInt("tgCpu")
}

func (s *SettingService) GetTgLang() (string, error) {
	return s.getString("tgLang")
}

func (s *SettingService) GetTwoFactorEnable() (bool, error) {
	return s.getBool("twoFactorEnable")
}

func (s *SettingService) SetTwoFactorEnable(value bool) error {
	return s.setBool("twoFactorEnable", value)
}

func (s *SettingService) GetTwoFactorToken() (string, error) {
	return s.getString("twoFactorToken")
}

func (s *SettingService) SetTwoFactorToken(value string) error {
	return s.setString("twoFactorToken", value)
}

func (s *SettingService) GetPort() (int, error) {
	return s.getInt("webPort")
}

func (s *SettingService) SetPort(port int) error {
	return s.setInt("webPort", port)
}

func (s *SettingService) SetCertFile(webCertFile string) error {
	return s.setString("webCertFile", webCertFile)
}

func (s *SettingService) GetCertFile() (string, error) {
	return s.getString("webCertFile")
}

func (s *SettingService) SetKeyFile(webKeyFile string) error {
	return s.setString("webKeyFile", webKeyFile)
}

func (s *SettingService) GetKeyFile() (string, error) {
	return s.getString("webKeyFile")
}

func (s *SettingService) GetExpireDiff() (int, error) {
	return s.getInt("expireDiff")
}

func (s *SettingService) GetTrafficDiff() (int, error) {
	return s.getInt("trafficDiff")
}

func (s *SettingService) GetSessionMaxAge() (int, error) {
	return s.getInt("sessionMaxAge")
}

func (s *SettingService) GetRemarkModel() (string, error) {
	return s.getString("remarkModel")
}

func (s *SettingService) GetSecret() ([]byte, error) {
	secret, err := s.getString("secret")
	if secret == defaultValueMap["secret"] {
		err := s.saveSetting("secret", secret)
		if err != nil {
			logger.Warning("save secret failed:", err)
		}
	}
	return []byte(secret), err
}

func (s *SettingService) SetBasePath(basePath string) error {
	if !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	if !strings.HasSuffix(basePath, "/") {
		basePath += "/"
	}
	return s.setString("webBasePath", basePath)
}

func (s *SettingService) GetBasePath() (string, error) {
	basePath, err := s.getString("webBasePath")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	if !strings.HasSuffix(basePath, "/") {
		basePath += "/"
	}
	return basePath, nil
}

func (s *SettingService) GetTimeLocation() (*time.Location, error) {
	l, err := s.getString("timeLocation")
	if err != nil {
		return nil, err
	}
	location, err := time.LoadLocation(l)
	if err != nil {
		defaultLocation := defaultValueMap["timeLocation"]
		logger.Errorf("location <%v> not exist, using default location: %v", l, defaultLocation)
		location, err = time.LoadLocation(defaultLocation)
		if err != nil {
			logger.Errorf("failed to load default location, using UTC: %v", err)
			return time.UTC, nil
		}
		return location, nil
	}
	return location, nil
}

func (s *SettingService) GetSubEnable() (bool, error) {
	return s.getBool("subEnable")
}

func (s *SettingService) GetSubJsonEnable() (bool, error) {
	return s.getBool("subJsonEnable")
}

// GetSubGuardEnable 返回是否启用订阅防泄漏。
func (s *SettingService) GetSubGuardEnable() (bool, error) { return s.getBool("subGuardEnable") }

// GetShopEnable 返回流量商店开关。
func (s *SettingService) GetShopEnable() (bool, error) { return s.getBool("shopEnable") }

// GetSubGuardStrictUA 返回是否启用 UA 白名单（严格模式）。
func (s *SettingService) GetSubGuardStrictUA() (bool, error) { return s.getBool("subGuardStrictUA") }

// GetSubGuardRPM 返回每 IP 每分钟允许的订阅请求数。
func (s *SettingService) GetSubGuardRPM() (int, error) { return s.getInt("subGuardRPM") }

// GetSubGuardBlockMin 返回违规 IP 的封禁时长（分钟）。
func (s *SettingService) GetSubGuardBlockMin() (int, error) { return s.getInt("subGuardBlockMin") }

// GetVPSQuotaGB 返回套餐总流量（GB），0 表示未配置。
func (s *SettingService) GetVPSQuotaGB() (int, error) {
	v, err := s.getInt("vpsQuotaGB")
	if err != nil {
		return 0, nil
	}
	return v, nil
}

// GetVPSQuotaNotify 返回流量提醒阈值配置（如 "80,95"）。
func (s *SettingService) GetVPSQuotaNotify() (string, error) {
	return s.getString("vpsQuotaNotify")
}

// GetVPSQuotaNotified 返回本周期已提醒过的阈值状态（JSON）。
func (s *SettingService) GetVPSQuotaNotified() (string, error) {
	return s.getString("vpsQuotaNotified")
}

// SetVPSQuotaNotified 保存本周期已提醒状态，避免重复通知。
func (s *SettingService) SetVPSQuotaNotified(v string) error {
	return s.setString("vpsQuotaNotified", v)
}

// GetVPSProbeToken 返回外部探针上报用的令牌；为空表示不接受上报。
func (s *SettingService) GetVPSProbeToken() (string, error) {
	return s.getString("vpsProbeToken")
}

// SetVPSProbeToken 保存探针上报令牌。
func (s *SettingService) SetVPSProbeToken(v string) error {
	return s.setString("vpsProbeToken", v)
}

// GetVPSProbeTimeout 返回多少秒收不到探针上报就判定为失联，默认 180。
func (s *SettingService) GetVPSProbeTimeout() int {
	if v, err := s.getInt("vpsProbeTimeout"); err == nil && v >= 30 && v <= 3600 {
		return v
	}
	return defaultVPSProbeTimeout
}

// GetVPSProbeAlertEnabled 返回探针异常要不要推 Telegram，默认关闭。
// 2026-12-05 起默认关：家宽探针已停，告警只会重复误报。要恢复推送，在 settings 表写 vpsProbeAlertEnable=1。
func (s *SettingService) GetVPSProbeAlertEnabled() bool {
	if v, err := s.getBool("vpsProbeAlertEnable"); err == nil {
		return v
	}
	return false
}

// GetVPSResetDay 返回 VPS 流量重置日；没单独配置时回落到全局默认。
func (s *SettingService) GetVPSResetDay() (int, error) {
	if v, err := s.getInt("vpsResetDay"); err == nil && v >= 1 && v <= 31 {
		return v, nil
	}
	return s.getInt("defaultResetDay")
}

// GetLatencyConfig 返回三网延迟监测的运行参数。
// interval 单位分钟（1..60），retentionDays 单位天（1..90）。
func (s *SettingService) GetLatencyConfig() (enabled bool, interval int, retentionDays int, targetsJSON string) {
	enabled = true
	if v, err := s.getBool("latencyEnable"); err == nil {
		enabled = v
	}
	// 间隔单位是「秒」，支持 1 秒级。
	// 老版本存的是分钟（latencyInterval），没写过 latencyIntervalSec 时按分钟换算。
	interval = 300
	if v, err := s.getInt("latencyIntervalSec"); err == nil && v >= 1 && v <= 3600 {
		interval = v
	} else if v, err := s.getInt("latencyInterval"); err == nil && v >= 1 && v <= 60 {
		interval = v * 60
	}
	retentionDays = 30
	if v, err := s.getInt("latencyRetentionDays"); err == nil && v >= 1 && v <= 90 {
		retentionDays = v
	}
	targetsJSON, _ = s.getString("latencyTargets")
	return
}

func (s *SettingService) GetSubTitle() (string, error) {
	return s.getString("subTitle")
}

func (s *SettingService) GetSubSupportUrl() (string, error) {
	return s.getString("subSupportUrl")
}

func (s *SettingService) GetSubProfileUrl() (string, error) {
	return s.getString("subProfileUrl")
}

func (s *SettingService) GetSubAnnounce() (string, error) {
	return s.getString("subAnnounce")
}

func (s *SettingService) GetSubEnableRouting() (bool, error) {
	return s.getBool("subEnableRouting")
}

func (s *SettingService) GetSubRoutingRules() (string, error) {
	return s.getString("subRoutingRules")
}

func (s *SettingService) GetSubListen() (string, error) {
	return s.getString("subListen")
}

func (s *SettingService) GetSubPort() (int, error) {
	return s.getInt("subPort")
}

func (s *SettingService) GetSubPath() (string, error) {
	return s.getString("subPath")
}

func (s *SettingService) GetSubJsonPath() (string, error) {
	return s.getString("subJsonPath")
}

func (s *SettingService) GetSubDomain() (string, error) {
	return s.getString("subDomain")
}

func (s *SettingService) SetSubCertFile(subCertFile string) error {
	return s.setString("subCertFile", subCertFile)
}

func (s *SettingService) GetSubCertFile() (string, error) {
	return s.getString("subCertFile")
}

func (s *SettingService) SetSubKeyFile(subKeyFile string) error {
	return s.setString("subKeyFile", subKeyFile)
}

func (s *SettingService) GetSubKeyFile() (string, error) {
	return s.getString("subKeyFile")
}

func (s *SettingService) GetSubUpdates() (string, error) {
	return s.getString("subUpdates")
}

func (s *SettingService) GetSubEncrypt() (bool, error) {
	return s.getBool("subEncrypt")
}

func (s *SettingService) GetSubShowInfo() (bool, error) {
	return s.getBool("subShowInfo")
}

func (s *SettingService) GetPageSize() (int, error) {
	return s.getInt("pageSize")
}

func (s *SettingService) GetSubURI() (string, error) {
	return s.getString("subURI")
}

func (s *SettingService) GetSubJsonURI() (string, error) {
	return s.getString("subJsonURI")
}

func (s *SettingService) GetSubClashEnable() (bool, error) {
	return s.getBool("subClashEnable")
}

func (s *SettingService) GetSubClashPath() (string, error) {
	return s.getString("subClashPath")
}

func (s *SettingService) GetSubClashURI() (string, error) {
	return s.getString("subClashURI")
}

func (s *SettingService) GetSubJsonFragment() (string, error) {
	return s.getString("subJsonFragment")
}

func (s *SettingService) GetSubJsonNoises() (string, error) {
	return s.getString("subJsonNoises")
}

func (s *SettingService) GetSubJsonMux() (string, error) {
	return s.getString("subJsonMux")
}

func (s *SettingService) GetSubJsonRules() (string, error) {
	return s.getString("subJsonRules")
}

// GetHy2HopPorts 返回 hysteria2 端口跳跃范围（如 "30000-31000"），空表示不输出 ports/hop-interval。
func (s *SettingService) GetHy2HopPorts() string {
	v, err := s.getString("hy2HopPorts")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func (s *SettingService) GetDatepicker() (string, error) {
	return s.getString("datepicker")
}

func (s *SettingService) GetWarp() (string, error) {
	return s.getString("warp")
}

func (s *SettingService) SetWarp(data string) error {
	return s.setString("warp", data)
}

func (s *SettingService) GetNord() (string, error) {
	return s.getString("nord")
}

func (s *SettingService) SetNord(data string) error {
	return s.setString("nord", data)
}

func (s *SettingService) GetExternalTrafficInformEnable() (bool, error) {
	return s.getBool("externalTrafficInformEnable")
}

func (s *SettingService) SetExternalTrafficInformEnable(value bool) error {
	return s.setBool("externalTrafficInformEnable", value)
}

func (s *SettingService) GetExternalTrafficInformURI() (string, error) {
	return s.getString("externalTrafficInformURI")
}

func (s *SettingService) SetExternalTrafficInformURI(InformURI string) error {
	return s.setString("externalTrafficInformURI", InformURI)
}

func (s *SettingService) GetIpLimitEnable() (bool, error) {
	accessLogPath, err := xray.GetAccessLogPath()
	if err != nil {
		// config.json 不存在（xray 尚未启动），IP 限制默认禁用
		return false, nil
	}
	return (accessLogPath != "none" && accessLogPath != ""), nil
}

// GetLdapEnable returns whether LDAP is enabled.
func (s *SettingService) GetLdapEnable() (bool, error) {
	return s.getBool("ldapEnable")
}

func (s *SettingService) GetLdapHost() (string, error) {
	return s.getString("ldapHost")
}

func (s *SettingService) GetLdapPort() (int, error) {
	return s.getInt("ldapPort")
}

func (s *SettingService) GetLdapUseTLS() (bool, error) {
	return s.getBool("ldapUseTLS")
}

func (s *SettingService) GetLdapBindDN() (string, error) {
	return s.getString("ldapBindDN")
}

func (s *SettingService) GetLdapPassword() (string, error) {
	return s.getString("ldapPassword")
}

func (s *SettingService) GetLdapBaseDN() (string, error) {
	return s.getString("ldapBaseDN")
}

func (s *SettingService) GetLdapUserFilter() (string, error) {
	return s.getString("ldapUserFilter")
}

func (s *SettingService) GetLdapUserAttr() (string, error) {
	return s.getString("ldapUserAttr")
}

func (s *SettingService) GetLdapVlessField() (string, error) {
	return s.getString("ldapVlessField")
}

func (s *SettingService) GetLdapSyncCron() (string, error) {
	return s.getString("ldapSyncCron")
}

func (s *SettingService) GetLdapFlagField() (string, error) {
	return s.getString("ldapFlagField")
}

func (s *SettingService) GetLdapTruthyValues() (string, error) {
	return s.getString("ldapTruthyValues")
}

func (s *SettingService) GetLdapInvertFlag() (bool, error) {
	return s.getBool("ldapInvertFlag")
}

func (s *SettingService) GetLdapInboundTags() (string, error) {
	return s.getString("ldapInboundTags")
}

func (s *SettingService) GetLdapAutoCreate() (bool, error) {
	return s.getBool("ldapAutoCreate")
}

func (s *SettingService) GetLdapAutoDelete() (bool, error) {
	return s.getBool("ldapAutoDelete")
}

func (s *SettingService) GetLdapDefaultTotalGB() (int, error) {
	return s.getInt("ldapDefaultTotalGB")
}

func (s *SettingService) GetLdapDefaultExpiryDays() (int, error) {
	return s.getInt("ldapDefaultExpiryDays")
}

func (s *SettingService) GetLdapDefaultLimitIP() (int, error) {
	return s.getInt("ldapDefaultLimitIP")
}

// GetDbBackupEnabled returns whether automatic database backup is enabled.
func (s *SettingService) GetDbBackupEnabled() (bool, error) {
	return s.getBool("dbBackupEnable")
}

// SetDbBackupEnabled enables or disables automatic database backup.
func (s *SettingService) SetDbBackupEnabled(enabled bool) error {
	return s.setString("dbBackupEnable", fmt.Sprint(enabled))
}

// GetDbBackupPath returns the directory path for database backups.
func (s *SettingService) GetDbBackupPath() (string, error) {
	return s.getString("dbBackupPath")
}

// SetDbBackupPath sets the directory path for database backups.
func (s *SettingService) SetDbBackupPath(path string) error {
	return s.setString("dbBackupPath", path)
}

// GetDbBackupRetention returns the number of database backups to retain.
func (s *SettingService) GetDbBackupRetention() (int, error) {
	return s.getInt("dbBackupRetention")
}

// SetDbBackupRetention sets the number of database backups to retain.
func (s *SettingService) SetDbBackupRetention(retention int) error {
	return s.setString("dbBackupRetention", fmt.Sprint(retention))
}

// GetXrayRestartEnabled returns whether periodic xray restart is enabled.
func (s *SettingService) GetXrayRestartEnabled() (bool, error) {
	return s.getBool("xrayRestartEnable")
}

// SetXrayRestartEnabled enables or disables periodic xray restart.
func (s *SettingService) SetXrayRestartEnabled(enabled bool) error {
	return s.setString("xrayRestartEnable", fmt.Sprint(enabled))
}

// GetXrayRestartCron returns the cron expression for xray restart schedule.
func (s *SettingService) GetXrayRestartCron() (string, error) {
	return s.getString("xrayRestartCron")
}

// SetXrayRestartCron sets the cron expression for xray restart schedule.
func (s *SettingService) SetXrayRestartCron(cron string) error {
	return s.setString("xrayRestartCron", cron)
}

// GetUriRandomizeEnable returns whether panel URI path randomization is enabled.
func (s *SettingService) GetUriRandomizeEnable() (bool, error) {
	return s.getBool("uriRandomizeEnable")
}

// SetUriRandomizeEnable enables or disables panel URI path randomization.
func (s *SettingService) SetUriRandomizeEnable(enabled bool) error {
	return s.setString("uriRandomizeEnable", fmt.Sprint(enabled))
}

// GetApiKey returns the API key for remote management access.
func (s *SettingService) GetApiKey() (string, error) {
	return s.getString("apiKey")
}

// SetApiKey sets the API key for remote management access.
func (s *SettingService) SetApiKey(key string) error {
	return s.setString("apiKey", key)
}

// UpdateAllSetting 保存设置。
//
// onlyKeys 非空时（一般是本次请求实际提交上来的 form 字段名）只保存这些字段。
// 之前是无条件整份覆盖：前端某个页面没声明的字段（历史上漏了 vpsName、dbBackupEnable、
// subGuard 等 23 个）会被后端按零值写回数据库，表现为「VPS 配置 / 备份设置老是自己清空」。
func (s *SettingService) UpdateAllSetting(allSetting *entity.AllSetting, onlyKeys ...string) error {
	// 只提交了部分字段时，按提交的字段校验：没提交的 port/ip 是零值，
	// 整份 CheckValid 会误报 "web port is not a valid port: 0"。
	if len(onlyKeys) > 0 {
		present := make(map[string]bool, len(onlyKeys))
		for _, k := range onlyKeys {
			present[k] = true
		}
		if err := allSetting.CheckValidKeys(present); err != nil {
			return err
		}
	} else if err := allSetting.CheckValid(); err != nil {
		return err
	}

	// 防御：重置策略 / 重置日被前端写成空值或 0 时回落到合法值。
	// 否则「新建入站自动带入默认」的逻辑会因为读到空值而静默失效。
	if !validResetMethods[allSetting.DefaultResetMethod] {
		allSetting.DefaultResetMethod = "never"
	}
	if allSetting.DefaultResetDay < 1 || allSetting.DefaultResetDay > 31 {
		allSetting.DefaultResetDay = 1
	}

	allow := make(map[string]bool, len(onlyKeys))
	for _, k := range onlyKeys {
		allow[k] = true
	}
	// 被夹到合法值的这两项即便请求里没带，也要落库，保持原行为
	if len(onlyKeys) > 0 {
		allow["defaultResetMethod"] = true
		allow["defaultResetDay"] = true
	}

	v := reflect.ValueOf(allSetting).Elem()
	t := reflect.TypeFor[entity.AllSetting]()
	fields := reflect_util.GetFields(t)
	errs := make([]error, 0)
	for _, field := range fields {
		key := field.Tag.Get("json")
		if len(allow) > 0 && !allow[key] {
			continue
		}
		fieldV := v.FieldByName(field.Name)
		var value string
		if fieldV.Kind() == reflect.Slice {
			// 数组型配置按 JSON 存储；fmt.Sprint 会写成 Go 的 "[3 5]" 让读取端解析失败
			b, err := json.Marshal(fieldV.Interface())
			if err != nil {
				errs = append(errs, err)
				continue
			}
			value = string(b)
		} else {
			value = fmt.Sprint(fieldV.Interface())
		}
		if err := s.saveSetting(key, value); err != nil {
			errs = append(errs, err)
		}
	}
	return common.Combine(errs...)
}

func (s *SettingService) GetDefaultXrayConfig() (any, error) {
	var jsonData any
	err := json.Unmarshal([]byte(xrayTemplateConfig), &jsonData)
	if err != nil {
		return nil, err
	}
	return jsonData, nil
}

func extractHostname(host string) string {
	h, _, err := net.SplitHostPort(host)
	// Err is not nil means host does not contain port
	if err != nil {
		h = host
	}

	ip := net.ParseIP(h)
	// If it's not an IP, return as is
	if ip == nil {
		return h
	}

	// If it's an IPv4, return as is
	if ip.To4() != nil {
		return h
	}

	// IPv6 needs bracketing
	return "[" + h + "]"
}

func (s *SettingService) GetDefaultSettings(host string) (any, error) {
	type settingFunc func() (any, error)
	settings := map[string]settingFunc{
		"expireDiff":     func() (any, error) { return s.GetExpireDiff() },
		"trafficDiff":    func() (any, error) { return s.GetTrafficDiff() },
		"pageSize":       func() (any, error) { return s.GetPageSize() },
		"defaultCert":    func() (any, error) { return s.GetCertFile() },
		"defaultKey":     func() (any, error) { return s.GetKeyFile() },
		"tgBotEnable":    func() (any, error) { return s.GetTgbotEnabled() },
		"subEnable":      func() (any, error) { return s.GetSubEnable() },
		"subJsonEnable":  func() (any, error) { return s.GetSubJsonEnable() },
		"subClashEnable": func() (any, error) { return s.GetSubClashEnable() },
		"subTitle":       func() (any, error) { return s.GetSubTitle() },
		"subURI":         func() (any, error) { return s.GetSubURI() },
		"subJsonURI":     func() (any, error) { return s.GetSubJsonURI() },
		"subClashURI":    func() (any, error) { return s.GetSubClashURI() },
		"remarkModel":    func() (any, error) { return s.GetRemarkModel() },
		"datepicker":     func() (any, error) { return s.GetDatepicker() },
		"ipLimitEnable":  func() (any, error) { return s.GetIpLimitEnable() },
		"webDomain":      func() (any, error) { return s.GetWebDomain() },
	}

	result := make(map[string]any)

	for key, fn := range settings {
		value, err := fn()
		if err != nil {
			return "", err
		}
		result[key] = value
	}

	subEnable := result["subEnable"].(bool)
	subJsonEnable := false
	if v, ok := result["subJsonEnable"]; ok {
		if b, ok2 := v.(bool); ok2 {
			subJsonEnable = b
		}
	}
	subClashEnable := false
	if v, ok := result["subClashEnable"]; ok {
		if b, ok2 := v.(bool); ok2 {
			subClashEnable = b
		}
	}
	if (subEnable && result["subURI"].(string) == "") || (subJsonEnable && result["subJsonURI"].(string) == "") || (subClashEnable && result["subClashURI"].(string) == "") {
		subURI := ""
		subTitle, _ := s.GetSubTitle()
		subPort, _ := s.GetSubPort()
		subPath, _ := s.GetSubPath()
		subJsonPath, _ := s.GetSubJsonPath()
		subClashPath, _ := s.GetSubClashPath()
		subDomain, _ := s.GetSubDomain()
		subKeyFile, _ := s.GetSubKeyFile()
		subCertFile, _ := s.GetSubCertFile()
		subTLS := false
		if subKeyFile != "" && subCertFile != "" {
			subTLS = true
		}
		if subDomain == "" {
			subDomain = extractHostname(host)
		}
		if subTLS {
			subURI = "https://"
		} else {
			subURI = "http://"
		}
		if (subPort == 443 && subTLS) || (subPort == 80 && !subTLS) {
			subURI += subDomain
		} else {
			subURI += fmt.Sprintf("%s:%d", subDomain, subPort)
		}
		if subEnable && result["subURI"].(string) == "" {
			result["subURI"] = subURI + subPath
		}
		if result["subTitle"].(string) == "" {
			result["subTitle"] = subTitle
		}
		if subJsonEnable && result["subJsonURI"].(string) == "" {
			result["subJsonURI"] = subURI + subJsonPath
		}
		if subClashEnable && result["subClashURI"].(string) == "" {
			result["subClashURI"] = subURI + subClashPath
		}
	}

	return result, nil
}
