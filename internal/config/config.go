package config

import (
	"fmt"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	DBURL       string        `mapstructure:"DB_URL"`
	Port        string        `mapstructure:"PORT"`
	HTTPTimeout time.Duration `mapstructure:"HTTP_TIMEOUT"`
	Env         string        `mapstructure:"ENV"`
	ExternalAPI ExternalAPIConfig
}

type ExternalAPIConfig struct {
	AgifyURL       string `mapstructure:"AGIFY_URL"`
	GenderizeURL   string `mapstructure:"GENDERIZE_URL"`
	NationalizeURL string `mapstructure:"NATIONALIZE_URL"`
}

func LoadConfig() (*Config, error) {
	viper.AutomaticEnv()

	viper.SetDefault("DB_URL", "postgres://postgres:password@localhost:5432/persons?sslmode=disable")
	viper.SetDefault("PORT", "8080")
	viper.SetDefault("HTTP_TIMEOUT", "10s")
	viper.SetDefault("ENV", "development")
	viper.SetDefault("AGIFY_URL", "https://api.agify.io")
	viper.SetDefault("GENDERIZE_URL", "https://api.genderize.io")
	viper.SetDefault("NATIONALIZE_URL", "https://api.nationalize.io")

	viper.SetConfigFile(".env")
	if err := viper.ReadInConfig(); err == nil {
		fmt.Println("Using config file:", viper.ConfigFileUsed())
	}

	var config Config
	if err := viper.Unmarshal(&config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	if err := viper.Unmarshal(&config.ExternalAPI); err != nil {
		return nil, fmt.Errorf("failed to unmarshal external api config: %w", err)
	}

	return &config, nil
}
