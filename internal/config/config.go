package config

import (
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

type Config struct {
	Log   LogConfig   `mapstructure:"log"`
	Store StoreConfig `mapstructure:"store"`
	SMTP  SMTPConfig  `mapstructure:"smtp"`
	IMAP  IMAPConfig  `mapstructure:"imap"`
	API   APIConfig   `mapstructure:"api"`

	// Accounts are created, or their password updated, when serve starts.
	Accounts []AccountConfig `mapstructure:"accounts"`
}

type LogConfig struct {
	Level   string           `mapstructure:"level"`
	Console LogConsoleConfig `mapstructure:"console"`
	File    LogFileConfig    `mapstructure:"file"`
}

type LogConsoleConfig struct {
	Enabled bool `mapstructure:"enabled"`
	Color   bool `mapstructure:"color"`
	JSON    bool `mapstructure:"json"`
}

type LogFileConfig struct {
	Path string `mapstructure:"path"`
	JSON bool   `mapstructure:"json"`
}

// StoreConfig is the SQLite database. ":memory:" keeps nothing on disk.
type StoreConfig struct {
	Path string `mapstructure:"path"`
}

type SMTPConfig struct {
	Enabled bool      `mapstructure:"enabled"`
	Address string    `mapstructure:"address"`
	Domain  string    `mapstructure:"domain"`
	TLS     TLSConfig `mapstructure:"tls"`
}

type IMAPConfig struct {
	Enabled bool      `mapstructure:"enabled"`
	Address string    `mapstructure:"address"`
	TLS     TLSConfig `mapstructure:"tls"`
}

// APIConfig is the HTTP API. When Token is set, requests must send it as
// "Authorization: Bearer <token>". URL is where the CLI commands reach the
// API; by default, Address.
type APIConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Address string `mapstructure:"address"`
	Token   string `mapstructure:"token"`
	URL     string `mapstructure:"url"`
}

// ClientURL returns the URL of the API for the CLI commands.
func (c APIConfig) ClientURL() string {
	if c.URL != "" {
		return c.URL
	}

	host, port, err := net.SplitHostPort(c.Address)
	if err != nil {
		return "http://" + c.Address
	}

	// A server listening on every address is reached on the loopback.
	if host == "" ||
		net.ParseIP(host) != nil && net.ParseIP(host).IsUnspecified() {
		host = "127.0.0.1"
	}

	return "http://" + net.JoinHostPort(host, port)
}

// TLSConfig enables STARTTLS when both files are set.
type TLSConfig struct {
	Cert string `mapstructure:"cert"`
	Key  string `mapstructure:"key"`
}

var defaults = map[string]any{
	"log.level":           "info",
	"log.console.enabled": true,
	"log.console.color":   true,
	"log.console.json":    false,
	"log.file.path":       "",
	"log.file.json":       true,
	"store.path":          "postiche.db",
	"smtp.enabled":        true,
	"smtp.address":        "127.0.0.1:2525",
	"smtp.domain":         "localhost",
	"smtp.tls.cert":       "",
	"smtp.tls.key":        "",
	"imap.enabled":        true,
	"imap.address":        "127.0.0.1:1143",
	"imap.tls.cert":       "",
	"imap.tls.key":        "",
	"api.enabled":         true,
	"api.address":         "127.0.0.1:8025",
	"api.token":           "",
	"api.url":             "",
	"accounts":            []any{},
}

// Command-line flags and the settings they override.
var flagKeys = map[string]string{
	"log-level":    "log.level",
	"smtp-address": "smtp.address",
	"smtp-domain":  "smtp.domain",
	"imap-address": "imap.address",
	"api-address":  "api.address",
	"api-url":      "api.url",
	"store":        "store.path",
}

// Load reads the configuration, by order of precedence, from the flags, the
// POSTICHE_* environment variables, the config file and the defaults. The
// config file is optional unless path is set.
func Load(path string, flags *pflag.FlagSet) (*Config, error) {
	v := viper.New()

	for key, value := range defaults {
		v.SetDefault(key, value)
	}

	for name, key := range flagKeys {
		if flag := flags.Lookup(name); flag != nil {
			if err := v.BindPFlag(key, flag); err != nil {
				return nil, err
			}
		}
	}

	v.SetEnvPrefix("postiche")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	v.AutomaticEnv()

	if path != "" {
		v.SetConfigFile(path)
	} else {
		v.SetConfigName("postiche")
		v.SetConfigType("yaml")
		v.AddConfigPath(".")
		v.AddConfigPath("$HOME/.config/postiche")
		v.AddConfigPath("/etc/postiche")
	}

	if err := v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if path != "" || !errors.As(err, &notFound) {
			return nil, fmt.Errorf("read config: %w", err)
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg, viper.DecodeHook(
		mapstructure.ComposeDecodeHookFunc(
			accountsHook(),
			// viper's default hooks
			mapstructure.StringToTimeDurationHookFunc(),
			mapstructure.StringToSliceHookFunc(","),
		),
	)); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	return &cfg, nil
}
