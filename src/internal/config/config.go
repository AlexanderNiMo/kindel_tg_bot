package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Config struct {
	Telegram struct {
		Token string `yaml:"token"`
	} `yaml:"telegram"`
	Log struct {
		Level slog.Level `yaml:"level"`
	} `yaml:"log"`
}

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}

	var cfg Config
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		// Parser errors can contain values from the configuration, including secrets.
		return Config{}, errors.New("invalid YAML configuration: check field names, types and log.level")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Config{}, errors.New("expected a single YAML configuration document")
	}
	if token := os.Getenv("TELEGRAM_BOT_TOKEN"); token != "" {
		cfg.Telegram.Token = token
	}
	if strings.TrimSpace(cfg.Telegram.Token) == "" {
		return Config{}, errors.New("telegram.token is required")
	}
	return cfg, nil
}
