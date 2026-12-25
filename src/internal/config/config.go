package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"time"

	"go.yaml.in/yaml/v3"

	"kindell_send_tg_bot/src/internal/diagnostic"
)

type SMTP struct {
	MaxAlbumBytes int64         `yaml:"max_album_bytes"`
	Host          string        `yaml:"host"`
	Port          int           `yaml:"port"`
	TLS           string        `yaml:"tls"`
	From          string        `yaml:"from"`
	Username      string        `yaml:"username"`
	Password      string        `yaml:"password"`
	Timeout       time.Duration `yaml:"timeout"`
}

type Download struct {
	MaxAttempts    int           `yaml:"max_attempts"`
	AttemptTimeout time.Duration `yaml:"attempt_timeout"`
	InitialBackoff time.Duration `yaml:"initial_backoff"`
	MaxBackoff     time.Duration `yaml:"max_backoff"`
}

type OnlineMetadata struct {
	Enabled       bool          `yaml:"enabled"`
	Timeout       time.Duration `yaml:"timeout"`
	DownloadCover bool          `yaml:"download_cover"`
	Plugins       []string      `yaml:"plugins"`
}

type Conversion struct {
	OnlineMetadata OnlineMetadata `yaml:"online_metadata"`
	MaxAttempts    int            `yaml:"max_attempts"`
	AttemptTimeout time.Duration  `yaml:"attempt_timeout"`
}

type Proxy struct {
	URL      string `yaml:"url"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

type CatalogProxy struct {
	Proxy       `yaml:",inline"`
	PasswordEnv string `yaml:"password_env"`
}

type Catalog struct {
	Proxy          CatalogProxy `yaml:"proxy"`
	Name           string       `yaml:"name"`
	URL            string       `yaml:"url"`
	AllowedOrigins []string     `yaml:"allowed_origins"`
}

type Config struct {
	OPDS struct {
		Catalogs []Catalog `yaml:"catalogs"`
	} `yaml:"opds"`
	Download   Download   `yaml:"download"`
	Conversion Conversion `yaml:"conversion"`
	SMTP       SMTP       `yaml:"smtp"`
	Auth       struct {
		SigningKey string `yaml:"signing_key"`
	} `yaml:"auth"`
	Database struct {
		Path string `yaml:"path"`
	} `yaml:"database"`
	Telegram struct {
		AlbumWait time.Duration `yaml:"album_wait"`
		Token     string        `yaml:"token"`
		Proxy     Proxy         `yaml:"proxy"`
	} `yaml:"telegram"`
	Log struct {
		Level slog.Level `yaml:"level"`
	} `yaml:"log"`
}

var yamlLine = regexp.MustCompile(`(?:^|\s)line ([0-9]+):`)

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}

	cfg := Config{
		SMTP:       SMTP{MaxAlbumBytes: 50_000_000},
		Conversion: Conversion{MaxAttempts: 2, AttemptTimeout: time.Minute, OnlineMetadata: OnlineMetadata{Enabled: true, Timeout: 10 * time.Second, DownloadCover: true, Plugins: []string{"Google"}}},
		Download:   Download{MaxAttempts: 20, AttemptTimeout: 5 * time.Minute, InitialBackoff: time.Second, MaxBackoff: time.Minute},
	}
	cfg.Telegram.AlbumWait = 2 * time.Second
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		// Parser errors can contain values from the configuration, including secrets.
		reason := "invalid YAML configuration"
		if line := yamlLine.FindStringSubmatch(err.Error()); line != nil {
			reason += " at line " + line[1]
		}
		return Config{}, fmt.Errorf("read %s: %w", path, diagnostic.Describe(reason+": check field names, types and log.level", err))
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err != nil {
			return Config{}, fmt.Errorf("read %s: %w", path, diagnostic.Describe("expected a single YAML configuration document", err))
		}
		return Config{}, errors.New("expected a single YAML configuration document")
	}
	if token := os.Getenv("TELEGRAM_BOT_TOKEN"); token != "" {
		cfg.Telegram.Token = token
	}
	if password := os.Getenv("TELEGRAM_PROXY_PASSWORD"); password != "" {
		cfg.Telegram.Proxy.Password = password
	}
	for i := range cfg.OPDS.Catalogs {
		proxy := &cfg.OPDS.Catalogs[i].Proxy
		if password := os.Getenv(proxy.PasswordEnv); password != "" {
			proxy.Password = password
		}
	}
	if key := os.Getenv("AUTH_SIGNING_KEY"); key != "" {
		cfg.Auth.SigningKey = key
	}
	if password := os.Getenv("SMTP_PASSWORD"); password != "" {
		cfg.SMTP.Password = password
	}
	if cfg.Telegram.AlbumWait <= 0 {
		return Config{}, errors.New("telegram.album_wait must be positive")
	}
	if cfg.SMTP.MaxAlbumBytes <= 0 {
		return Config{}, errors.New("smtp.max_album_bytes must be positive")
	}
	if cfg.Download.MaxAttempts < 1 || cfg.Download.AttemptTimeout <= 0 || cfg.Download.InitialBackoff <= 0 {
		return Config{}, errors.New("download.max_attempts, download.attempt_timeout and download.initial_backoff must be positive")
	}
	if cfg.Download.MaxBackoff < cfg.Download.InitialBackoff {
		return Config{}, errors.New("download.max_backoff must be at least download.initial_backoff")
	}
	if cfg.Conversion.OnlineMetadata.Enabled && cfg.Conversion.OnlineMetadata.Timeout <= 0 {
		return Config{}, errors.New("conversion.online_metadata.timeout must be positive")
	}
	if cfg.Conversion.MaxAttempts < 1 || cfg.Conversion.AttemptTimeout <= 0 {
		return Config{}, errors.New("conversion.max_attempts and conversion.attempt_timeout must be positive")
	}
	return cfg, nil
}
