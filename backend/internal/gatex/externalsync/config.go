package externalsync

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/viper"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

const (
	// ConfigKeyPrefix is the Viper configuration namespace.
	ConfigKeyPrefix = "gatex.external_sync"
	// EnabledConfigKey turns POST /api/v1/external-sync on or off.
	EnabledConfigKey = "gatex.external_sync.enabled"

	// DefaultEmailDomain is appended to non-email user accounts.
	DefaultEmailDomain = "aistack.com"
	// DefaultInitialBalance is minted once for each newly created member when
	// InitialBalance is omitted in source configuration (100,000,000 <= MaxTransferAmount 1e9).
	// Set initial_balance: 0 explicitly to disable automatic initial minting.
	DefaultInitialBalance = 100_000_000.0

	// MaxItemsPerRequest bounds total items across teams + users + keys.
	MaxItemsPerRequest = 200
	// MaxBodyBytes bounds a single HTTP request body (1 MiB).
	MaxBodyBytes int64 = 1 << 20

	// DefaultRateLimitRPM bounds requests per authenticated source per minute.
	DefaultRateLimitRPM = 120
	// MaxRateLimitRPM is the upper bound accepted for rate_limit_rpm.
	MaxRateLimitRPM = 6000
	// DefaultLogRetentionDays keeps external sync logs for 30 days by default.
	DefaultLogRetentionDays = 30
	// MaxLogRetentionDays is the upper bound accepted for log_retention_days.
	MaxLogRetentionDays = 3650
	// DefaultLogCleanupInterval controls how often expired sync logs are pruned.
	DefaultLogCleanupInterval = 1 * time.Hour
	defaultLogCleanupBatch    = 2000
	defaultLogCleanupMaxBatch = 20
)

var domainRE = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)

// SourceConfig configures one authenticated upstream gateway source.
type SourceConfig struct {
	Name            string   `mapstructure:"name" yaml:"name"`
	Tokens          []string `mapstructure:"tokens" yaml:"tokens"`
	EncryptionKeys  []string `mapstructure:"encryption_keys" yaml:"encryption_keys"`
	DefaultTeamID   int64    `mapstructure:"default_team_id" yaml:"default_team_id"`
	DefaultTeamCode string   `mapstructure:"default_team_code" yaml:"default_team_code"`
	DefaultParentID int64    `mapstructure:"default_parent_team_id" yaml:"default_parent_team_id"`
	GroupID         int64    `mapstructure:"group_id" yaml:"group_id"`
	EmailDomain     string   `mapstructure:"email_domain" yaml:"email_domain"`
	InitialBalance  *float64 `mapstructure:"initial_balance" yaml:"initial_balance"`
}

// Config configures the external sync endpoint.
type Config struct {
	Enabled          bool           `mapstructure:"enabled" yaml:"enabled"`
	RateLimitRPM     int            `mapstructure:"rate_limit_rpm" yaml:"rate_limit_rpm"`
	LogRetentionDays int            `mapstructure:"log_retention_days" yaml:"log_retention_days"`
	Sources          []SourceConfig `mapstructure:"sources" yaml:"sources"`
}

// EffectiveRateLimitRPM returns the effective per-source requests-per-minute limit.
func (c Config) EffectiveRateLimitRPM() int {
	if c.RateLimitRPM <= 0 {
		return DefaultRateLimitRPM
	}
	return c.RateLimitRPM
}

// EffectiveLogRetentionDays returns the effective log retention period in days
// (-1 disables automatic pruning).
func (c Config) EffectiveLogRetentionDays() int {
	if c.LogRetentionDays == 0 {
		return DefaultLogRetentionDays
	}
	return c.LogRetentionDays
}

type compiledSource struct {
	cfg            SourceConfig
	initialBalance float64
	cipher         *KeyCipher
}

// LoadConfig reads gatex.external_sync.* from v. When disabled, it returns
// Config{Enabled: false} without validating sources. When enabled, all source
// fields (tokens, AES-256 keys, default team, email domain, initial balance)
// are validated so misconfigurations fail fast at startup.
func LoadConfig(v *viper.Viper) (Config, error) {
	if v == nil || !v.GetBool(EnabledConfigKey) {
		return Config{Enabled: false}, nil
	}
	var cfg Config
	if err := v.UnmarshalKey(ConfigKeyPrefix, &cfg); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigKeyPrefix, err)
	}
	cfg.Enabled = v.GetBool(EnabledConfigKey)
	if _, err := compileConfig(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func compileConfig(cfg Config) ([]compiledSource, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	if cfg.RateLimitRPM < 0 || cfg.RateLimitRPM > MaxRateLimitRPM {
		return nil, fmt.Errorf("%s.rate_limit_rpm: must be between 0 and %d", ConfigKeyPrefix, MaxRateLimitRPM)
	}
	if cfg.LogRetentionDays < -1 || cfg.LogRetentionDays > MaxLogRetentionDays {
		return nil, fmt.Errorf("%s.log_retention_days: must be between -1 and %d", ConfigKeyPrefix, MaxLogRetentionDays)
	}
	if len(cfg.Sources) == 0 {
		return nil, fmt.Errorf("%s.sources: at least one source is required when enabled", ConfigKeyPrefix)
	}
	seenNames := make(map[string]struct{}, len(cfg.Sources))
	seenTokens := make(map[string]struct{})
	out := make([]compiledSource, 0, len(cfg.Sources))

	for i, src := range cfg.Sources {
		label := fmt.Sprintf("%s.sources[%d]", ConfigKeyPrefix, i)
		src.Name = strings.TrimSpace(src.Name)
		if src.Name == "" {
			return nil, fmt.Errorf("%s.name: is required", label)
		}
		if _, dup := seenNames[src.Name]; dup {
			return nil, fmt.Errorf("%s.name: duplicate source %q", label, src.Name)
		}
		seenNames[src.Name] = struct{}{}

		if len(src.Tokens) == 0 {
			return nil, fmt.Errorf("%s.tokens: at least one token is required", label)
		}
		tokens := make([]string, 0, len(src.Tokens))
		for j, rawTok := range src.Tokens {
			tok := strings.TrimSpace(rawTok)
			if tok == "" {
				return nil, fmt.Errorf("%s.tokens[%d]: is empty", label, j)
			}
			if _, dup := seenTokens[tok]; dup {
				return nil, fmt.Errorf("%s.tokens[%d]: duplicate token across sources", label, j)
			}
			seenTokens[tok] = struct{}{}
			tokens = append(tokens, tok)
		}
		src.Tokens = tokens

		cipher, err := NewKeyCipher(src.EncryptionKeys)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", label, err)
		}

		src.DefaultTeamCode = strings.TrimSpace(src.DefaultTeamCode)
		if src.DefaultTeamID <= 0 && src.DefaultTeamCode == "" {
			return nil, fmt.Errorf("%s: default_team_id or default_team_code is required", label)
		}
		if src.DefaultTeamCode != "" {
			if err := domain.ValidateNewTeamCode(src.DefaultTeamCode); err != nil {
				return nil, fmt.Errorf("%s.default_team_code: %w", label, err)
			}
		}

		src.EmailDomain = strings.ToLower(strings.TrimSpace(src.EmailDomain))
		if src.EmailDomain == "" {
			src.EmailDomain = DefaultEmailDomain
		}
		if !domainRE.MatchString(src.EmailDomain) {
			return nil, fmt.Errorf("%s.email_domain: invalid domain %q", label, src.EmailDomain)
		}

		initBal := DefaultInitialBalance
		if src.InitialBalance != nil {
			initBal = *src.InitialBalance
			if math.IsNaN(initBal) || math.IsInf(initBal, 0) || initBal < 0 || initBal > domain.MaxTransferAmount {
				return nil, fmt.Errorf("%s.initial_balance: must be between 0 and %.0f", label, domain.MaxTransferAmount)
			}
		}
		balCopy := initBal
		src.InitialBalance = &balCopy

		out = append(out, compiledSource{
			cfg:            src,
			initialBalance: initBal,
			cipher:         cipher,
		})
	}
	return out, nil
}
