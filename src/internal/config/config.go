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
	Host     string        `yaml:"host"`
	Port     int           `yaml:"port"`
	TLS      string        `yaml:"tls"`
	From     string        `yaml:"from"`
	Username string        `yaml:"username"`
	Password string        `yaml:"password"`
	Timeout  time.Duration `yaml:"timeout"`
}

type Conversion struct {
	MaxAttempts    int           `yaml:"max_attempts"`
	AttemptTimeout time.Duration `yaml:"attempt_timeout"`
}

type TelegramProxy struct {
	URL      string `yaml:"url"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

type Config struct {
	Conversion Conversion `yaml:"conversion"`
	SMTP       SMTP       `yaml:"smtp"`
	Auth       struct {
		SigningKey string `yaml:"signing_key"`
	} `yaml:"auth"`
	Database struct {
		Path string `yaml:"path"`
	} `yaml:"database"`
	Telegram struct {
		Token string        `yaml:"token"`
		Proxy TelegramProxy `yaml:"proxy"`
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

	cfg := Config{Conversion: Conversion{MaxAttempts: 2, AttemptTimeout: time.Minute}}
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
	if key := os.Getenv("AUTH_SIGNING_KEY"); key != "" {
		cfg.Auth.SigningKey = key
	}
	if password := os.Getenv("SMTP_PASSWORD"); password != "" {
		cfg.SMTP.Password = password
	}
	if cfg.Conversion.MaxAttempts < 1 || cfg.Conversion.AttemptTimeout <= 0 {
		return Config{}, errors.New("conversion.max_attempts and conversion.attempt_timeout must be positive")
	}
	return cfg, nil
}
