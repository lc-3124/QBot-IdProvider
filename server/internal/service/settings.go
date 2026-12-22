package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

// 配置相关错误
var (
	ErrSettingNotFound  = errors.New("未知配置项")
	ErrSettingLocked    = errors.New("该配置项被环境变量或 CONFIG_FILE 锁定，只读")
	ErrSettingSensitive = errors.New("敏感配置不允许通过后台修改")
)

// SettingView 是配置项的“当前值 + 来源 + 锁定状态”视图。
// 敏感项只返回掩码，永不回显明文。
type SettingView struct {
	Key         string `json:"key"`
	Env         string `json:"env"`
	Value       string `json:"value"`
	Source      string `json:"source"` // env | config | db | default
	Locked      bool   `json:"locked"` // 被显式进程环境变量锁定
	ReadOnly    bool   `json:"read_only"`
	Sensitive   bool   `json:"sensitive"`
	Editable    bool   `json:"editable"`
	Type        string `json:"type"`
	Default     string `json:"default"`
	Category    string `json:"category"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// SiteSettings 是渲染页面使用的站点视图（来自 settings/env/config 的有效值）。
type SiteSettings struct {
	Name          string
	Title         string
	Subtitle      string
	Footer        string
	Copy          string
	LogoURL       string
	AppEntryURL   string
	AppEntryLabel string
	LoginNotice   string
	LoginHint     string
	LoginDenied   string
	ErrorNotice   string
	ConsoleTitle  string
	BotName       string
	JoinQQURL     string
}

// resolveSetting 按 env > config > db > default 解析一项配置。
func (s *Service) resolveSetting(ctx context.Context, def config.SettingDef) (string, config.Origin, error) {
	if s.cfg != nil {
		if raw, ok := s.cfg.Raw(def.Key); ok {
			if raw.Source == config.OriginEnv || raw.Source == config.OriginConfig {
				return raw.Value, raw.Source, nil
			}
		}
	}
	if !def.Sensitive && def.Editable {
		var rec model.Setting
		err := s.db.WithContext(ctx).Where(&model.Setting{Key: def.Key}).First(&rec).Error
		if err == nil {
			return rec.Value, config.OriginDB, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return "", config.OriginDefault, err
		}
	}
	if s.cfg != nil {
		if raw, ok := s.cfg.Raw(def.Key); ok && raw.Source == config.OriginDefault {
			return raw.Value, config.OriginDefault, nil
		}
	}
	return s.staticFallback(def), config.OriginDefault, nil
}

// staticFallback 在 Config 由字面量构造（未经 Load）时从句段字段取值。
func (s *Service) staticFallback(def config.SettingDef) string {
	c := s.cfg
	if c == nil {
		return def.Default
	}
	switch def.Key {
	case config.KeySiteTitle:
		return firstNonEmpty(c.Site.Title, c.Site.Name, def.Default)
	case config.KeySiteSubtitle:
		return firstNonEmpty(c.Site.Subtitle, def.Default)
	case config.KeySiteFooter:
		return firstNonEmpty(c.Site.Footer, def.Default)
	case config.KeySiteLogoURL:
		return firstNonEmpty(c.Site.LogoURL, def.Default)
	case config.KeySiteAppEntryURL:
		return strings.TrimRight(firstNonEmpty(c.Site.AppEntryURL, c.OpenListURL), "/")
	case config.KeySiteAppEntryLabel:
		return firstNonEmpty(c.Site.AppEntryLabel, def.Default)
	case config.KeyJoinQQURL:
		return c.Site.JoinQQURL
	case config.KeySiteLoginTip:
		return firstNonEmpty(c.Site.Copy, def.Default)
	case config.KeySiteLoginNotice:
		return c.Site.LoginNotice
	case config.KeySiteLoginHint:
		return firstNonEmpty(c.Site.LoginHint, def.Default)
	case config.KeySiteLoginDenied:
		return firstNonEmpty(c.Site.LoginDenied, def.Default)
	case config.KeySiteErrorNotice:
		return firstNonEmpty(c.Site.ErrorNotice, def.Default)
	case config.KeySiteConsoleTitle:
		return firstNonEmpty(c.Site.ConsoleTitle, def.Default)
	case config.KeyQQBotName:
		return firstNonEmpty(c.QQBot.Name, def.Default)
	case config.KeyQQBotTargetGroups:
		return strings.Join(c.QQBot.TargetGroups, ",")
	case config.KeyPolicyLoginCodeTTL:
		return durationOrString(c.Policy.LoginCodeTTL, def.Default)
	case config.KeyPolicySessionTTL:
		return durationOrString(c.Policy.SessionTTL, def.Default)
	case config.KeyPolicyBanOnLeave:
		return strconv.FormatBool(c.Policy.BanOnLeave)
	case config.KeyPolicyRejoinAutoUnban:
		return strconv.FormatBool(c.Policy.RejoinAutoUnban)
	case config.KeyOAuthAccessTokenTTL:
		return durationOrString(c.OIDC.AccessTokenTTL, def.Default)
	case config.KeyOAuthRefreshTokenTTL:
		return durationOrString(c.OIDC.RefreshTokenTTL, def.Default)
	case config.KeyOAuthAuthCodeTTL:
		return durationOrString(c.OIDC.AuthCodeTTL, def.Default)
	case config.KeyOAuthIDTokenTTL:
		return durationOrString(c.OIDC.IDTokenTTL, def.Default)
	case config.KeySecuritySessionSecret:
		return c.SessionSecret
	case config.KeySecurityAdminToken:
		return c.AdminToken
	case config.KeyOAuthLegacyClientSecret:
		return c.OIDC.ClientSecret
	case config.KeyDBMySQLDSN:
		return c.MySQLDSN
	case config.KeyRedisPassword:
		return c.RedisPassword
	case config.KeyQQBotAppSecret:
		return c.QQBot.AppSecret
	}
	return def.Default
}

func durationOrString(d time.Duration, def string) string {
	if d > 0 {
		return d.String()
	}
	return def
}

// GetSetting 返回一项配置的当前值、来源与锁定状态。
func (s *Service) GetSetting(ctx context.Context, key string) (*SettingView, error) {
	def, ok := config.Def(key)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSettingNotFound, key)
	}
	value, src, err := s.resolveSetting(ctx, def)
	if err != nil {
		return nil, err
	}
	v := buildSettingView(def, value, src)
	return &v, nil
}

// ListSettings 返回全部配置项（敏感项默认掩码）。
func (s *Service) ListSettings(ctx context.Context) ([]SettingView, error) {
	defs := config.Defs()
	out := make([]SettingView, 0, len(defs))
	for _, def := range defs {
		value, src, err := s.resolveSetting(ctx, def)
		if err != nil {
			return nil, err
		}
		out = append(out, buildSettingView(def, value, src))
	}
	return out, nil
}

func buildSettingView(def config.SettingDef, value string, src config.Origin) SettingView {
	view := SettingView{
		Key:         def.Key,
		Env:         def.Env,
		Source:      string(src),
		Locked:      src == config.OriginEnv,
		ReadOnly:    src == config.OriginEnv || src == config.OriginConfig || def.Sensitive || !def.Editable,
		Sensitive:   def.Sensitive,
		Editable:    def.Editable && !def.Sensitive,
		Type:        string(def.Kind),
		Default:     def.Default,
		Category:    def.Category,
		Label:       def.Label,
		Description: def.Description,
	}
	if def.Sensitive {
		if strings.TrimSpace(value) != "" {
			view.Value = "********"
		}
		return view
	}
	view.Value = value
	return view
}

// SetSetting 写入（或更新）一项非敏感、未被静态来源锁定的配置。
func (s *Service) SetSetting(ctx context.Context, key, value string) error {
	return s.SetSettings(ctx, map[string]string{key: value})
}

// SetSettings 批量写入配置；先整体校验，再在一个事务里 upsert。
func (s *Service) SetSettings(ctx context.Context, values map[string]string) error {
	type item struct {
		key   string
		value string
	}
	items := make([]item, 0, len(values))
	for key, raw := range values {
		def, ok := config.Def(key)
		if !ok {
			return fmt.Errorf("%w: %s", ErrSettingNotFound, key)
		}
		if def.Sensitive || !def.Editable {
			return fmt.Errorf("%w: %s", ErrSettingSensitive, key)
		}
		if s.cfg != nil {
			if rv, ok := s.cfg.Raw(key); ok && (rv.Source == config.OriginEnv || rv.Source == config.OriginConfig) {
				return fmt.Errorf("%w: %s", ErrSettingLocked, key)
			}
		}
		normalized, err := normalizeSettingValue(def, raw)
		if err != nil {
			return err
		}
		items = append(items, item{key: key, value: normalized})
	}

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		for _, it := range items {
			rec := model.Setting{Key: it.key, Value: it.value}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "key"}},
				DoUpdates: clause.Assignments(map[string]any{"value": it.value, "updated_at": now}),
			}).Create(&rec).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, it := range items {
		// 审计只记 key，不记值，避免意外把敏感内容写进日志。
		s.audit(ctx, "admin", "setting_update", it.key, "")
	}
	return nil
}

// DeleteSetting 删除数据库覆盖层，让该项回落到 CONFIG_FILE/默认值。
func (s *Service) DeleteSetting(ctx context.Context, key string) error {
	def, ok := config.Def(key)
	if !ok {
		return fmt.Errorf("%w: %s", ErrSettingNotFound, key)
	}
	if def.Sensitive || !def.Editable {
		return fmt.Errorf("%w: %s", ErrSettingSensitive, key)
	}
	if s.cfg != nil {
		if rv, ok := s.cfg.Raw(key); ok && (rv.Source == config.OriginEnv || rv.Source == config.OriginConfig) {
			return fmt.Errorf("%w: %s", ErrSettingLocked, key)
		}
	}
	if err := s.db.WithContext(ctx).Where(&model.Setting{Key: key}).Delete(&model.Setting{}).Error; err != nil {
		return err
	}
	s.audit(ctx, "admin", "setting_delete", key, "")
	return nil
}

func normalizeSettingValue(def config.SettingDef, raw string) (string, error) {
	switch def.Kind {
	case config.KindBool:
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return "", fmt.Errorf("%s 必须是布尔值 (true/false)", def.Key)
		}
		return strconv.FormatBool(b), nil
	case config.KindDuration:
		d, err := time.ParseDuration(strings.TrimSpace(raw))
		if err != nil || d <= 0 {
			return "", fmt.Errorf("%s 必须是正的时长，例如 5m / 168h", def.Key)
		}
		if def.Key == config.KeyPolicyLoginCodeTTL && d > 30*time.Minute {
			return "", fmt.Errorf("%s 必须在 (0, 30m] 内", def.Key)
		}
		return d.String(), nil
	case config.KindCSV:
		return strings.Join(splitCSVList(raw), ","), nil
	case config.KindString:
		v := strings.TrimSpace(raw)
		if def.Key == config.KeySiteAppEntryURL {
			v = strings.TrimRight(v, "/")
		}
		if def.Key == config.KeyJoinQQURL {
			if v != "" && !isHTTPURL(v) {
				return "", fmt.Errorf("%s 必须是 http:// 或 https:// 开头的完整链接（留空可隐藏按钮）", def.Key)
			}
			return v, nil
		}
		return v, nil
	default:
		return "", fmt.Errorf("%s 类型不支持写入", def.Key)
	}
}

func (s *Service) settingString(ctx context.Context, key string) string {
	def, ok := config.Def(key)
	if !ok {
		return ""
	}
	v, _, err := s.resolveSetting(ctx, def)
	if err != nil {
		s.log.Warn("读取配置失败，回落静态默认值", "key", key, "err", err)
		return s.staticFallback(def)
	}
	return v
}

func (s *Service) settingDuration(ctx context.Context, key string) time.Duration {
	def, ok := config.Def(key)
	if !ok {
		return 0
	}
	v, _, err := s.resolveSetting(ctx, def)
	if err != nil {
		v = s.staticFallback(def)
	}
	if d, err := time.ParseDuration(strings.TrimSpace(v)); err == nil && d > 0 {
		return d
	}
	if d, err := time.ParseDuration(def.Default); err == nil {
		return d
	}
	return 0
}

func (s *Service) settingBool(ctx context.Context, key string) bool {
	def, ok := config.Def(key)
	if !ok {
		return false
	}
	v, _, err := s.resolveSetting(ctx, def)
	if err != nil {
		v = s.staticFallback(def)
	}
	if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
		return b
	}
	b, _ := strconv.ParseBool(def.Default)
	return b
}

// AllowedGroups 返回当前生效的群白名单（实时读取 settings，空列表即 fail-closed）。
func (s *Service) AllowedGroups(ctx context.Context) []string {
	return splitCSVList(s.settingString(ctx, config.KeyQQBotTargetGroups))
}

// IsAllowedGroup 判断群是否在当前有效白名单内；白名单为空一律拒绝。
func (s *Service) IsAllowedGroup(ctx context.Context, groupOpenID string) bool {
	if groupOpenID == "" {
		return false
	}
	for _, g := range s.AllowedGroups(ctx) {
		if g == groupOpenID {
			return true
		}
	}
	return false
}

// SiteSettings 返回页面渲染所需的站点配置视图。
func (s *Service) SiteSettings(ctx context.Context) SiteSettings {
	botName := strings.TrimSpace(s.settingString(ctx, config.KeyQQBotName))
	hint := s.settingString(ctx, config.KeySiteLoginHint)
	switch {
	case strings.TrimSpace(hint) == "" || strings.TrimSpace(hint) == config.DefaultSiteLoginHint:
		if botName != "" {
			hint = strings.ReplaceAll(config.DefaultSiteLoginHint, "{bot}", botName)
		} else {
			hint = "在群里发送下面这串登录码"
		}
	case botName != "":
		hint = strings.ReplaceAll(hint, "{bot}", botName)
	default:
		hint = strings.ReplaceAll(hint, "@{bot}", "")
		hint = strings.ReplaceAll(hint, "{bot}", "")
		hint = strings.Join(strings.Fields(hint), " ")
	}
	siteTitle := nonEmptyDefault(s.settingString(ctx, config.KeySiteTitle), config.DefaultSiteName)
	footer := s.settingString(ctx, config.KeySiteFooter)
	if strings.TrimSpace(footer) == "" {
		footer = siteTitle
	}
	return SiteSettings{
		Name:          siteTitle,
		Title:         siteTitle,
		Subtitle:      s.settingString(ctx, config.KeySiteSubtitle),
		Footer:        footer,
		Copy:          s.settingString(ctx, config.KeySiteLoginTip),
		LogoURL:       nonEmptyDefault(s.settingString(ctx, config.KeySiteLogoURL), config.DefaultSiteLogoURL),
		AppEntryURL:   strings.TrimRight(s.settingString(ctx, config.KeySiteAppEntryURL), "/"),
		AppEntryLabel: nonEmptyDefault(s.settingString(ctx, config.KeySiteAppEntryLabel), config.DefaultSiteAppEntryLabel),
		LoginNotice:   s.settingString(ctx, config.KeySiteLoginNotice),
		LoginHint:     hint,
		LoginDenied:   nonEmptyDefault(s.settingString(ctx, config.KeySiteLoginDenied), config.DefaultSiteLoginDenied),
		ErrorNotice:   s.settingString(ctx, config.KeySiteErrorNotice),
		ConsoleTitle:  nonEmptyDefault(s.settingString(ctx, config.KeySiteConsoleTitle), config.DefaultSiteConsoleTitle),
		BotName:       botName,
		JoinQQURL:     sanitizeJoinQQURL(s.settingString(ctx, config.KeyJoinQQURL)),
	}
}

// isHTTPURL 判断是否为完整的 http/https 链接（scheme + 非空 host）。
func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return true
	default:
		return false
	}
}

// sanitizeJoinQQURL 对读取到的加入QQ群链接做 fail-closed 清洗：非法值一律归一为空串（隐藏按钮）。
func sanitizeJoinQQURL(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || !isHTTPURL(v) {
		return ""
	}
	return v
}

// BotName 返回当前生效的机器人显示名；未配置时返回空串（不再有硬编码兜底）。
func (s *Service) BotName(ctx context.Context) string {
	return strings.TrimSpace(s.settingString(ctx, config.KeyQQBotName))
}

// 以下为策略 / TTL 的实时读取接口；优先取 settings（若未被 env/CONFIG_FILE 锁定）。
func (s *Service) LoginCodeTTL(ctx context.Context) time.Duration {
	return s.settingDuration(ctx, config.KeyPolicyLoginCodeTTL)
}
func (s *Service) SessionTTL(ctx context.Context) time.Duration {
	return s.settingDuration(ctx, config.KeyPolicySessionTTL)
}
func (s *Service) AccessTokenTTL(ctx context.Context) time.Duration {
	return s.settingDuration(ctx, config.KeyOAuthAccessTokenTTL)
}
func (s *Service) RefreshTokenTTL(ctx context.Context) time.Duration {
	return s.settingDuration(ctx, config.KeyOAuthRefreshTokenTTL)
}
func (s *Service) AuthCodeTTL(ctx context.Context) time.Duration {
	return s.settingDuration(ctx, config.KeyOAuthAuthCodeTTL)
}
func (s *Service) IDTokenTTL(ctx context.Context) time.Duration {
	return s.settingDuration(ctx, config.KeyOAuthIDTokenTTL)
}
func (s *Service) BanOnLeave(ctx context.Context) bool {
	return s.settingBool(ctx, config.KeyPolicyBanOnLeave)
}
func (s *Service) RejoinAutoUnban(ctx context.Context) bool {
	return s.settingBool(ctx, config.KeyPolicyRejoinAutoUnban)
}

func splitCSVList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func nonEmptyDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}
