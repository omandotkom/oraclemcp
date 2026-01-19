package main

import (
	"fmt"
	"os"
)

// Config holds the application's configuration settings.
type Config struct {
	OracleUser     string
	OraclePassword string
	OracleConnectString string
	ServerPort     string
}

// LoadConfig loads configuration from environment variables.
func LoadConfig() (*Config, error) {
	cfg := &Config{
		ServerPort: "8080", // Default port
	}

	var found bool

	if cfg.OracleUser, found = os.LookupEnv("ORACLE_USER"); !found {
		return nil, fmt.Errorf("ORACLE_USER environment variable not set")
	}
	if cfg.OraclePassword, found = os.LookupEnv("ORACLE_PASSWORD"); !found {
		return nil, fmt.Errorf("ORACLE_PASSWORD environment variable not set")
	}
	if cfg.OracleConnectString, found = os.LookupEnv("ORACLE_CONNECT_STRING"); !found {
		return nil, fmt.Errorf("ORACLE_CONNECT_STRING environment variable not set")
	}

	if port, found := os.LookupEnv("SERVER_PORT"); found {
		cfg.ServerPort = port
	}

	return cfg, nil
}
