// Package config читает JSON-конфигурацию, флаги и переменные окружения сервера.
package config

import (
	"flag"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"
)

// Config содержит настройки HTTP-сервера, хранения метрик, подписей, шифрования, подсети и аудита.
type Config struct {
	// Addr задаёт адрес прослушивания HTTP: флаг -a, переменная ADDRESS.
	Addr string
	// GRPCAddr задаёт адрес прослушивания gRPC: -grpc-address, GRPC_ADDRESS.
	// Пустое значение отключает gRPC-сервер.
	GRPCAddr string
	// StoreInterval задаёт период сохранения; 0 включает синхронную запись.
	// Флаг -i и STORE_INTERVAL задают целые секунды, JSON store_interval — длительность.
	StoreInterval time.Duration
	// FileStoragePath задаёт путь к JSON-файлу метрик: -f, STORE_FILE, FILE_STORAGE_PATH.
	FileStoragePath string
	// Restore включает загрузку метрик из файла при запуске: -r, RESTORE.
	Restore bool
	// DatabaseDSN задаёт подключение PostgreSQL: -d, DATABASE_DSN; пустое значение выбирает файл.
	DatabaseDSN string
	// Key задаёт ключ HMAC: -k, KEY; пустое значение отключает HashMiddleware.
	Key string
	// CryptoKey задаёт путь к приватному RSA-ключу: -crypto-key, CRYPTO_KEY.
	// Пустое значение отключает расшифрование запросов.
	CryptoKey string
	// TrustedSubnet задаёт доверенную подсеть в CIDR: -t, TRUSTED_SUBNET.
	// Пустое значение отключает ограничение адресов агентов.
	TrustedSubnet string
	// AuditFile задаёт файл аудита: --audit-file, AUDIT_FILE; пустое значение отключает приёмник.
	AuditFile string
	// AuditURL задаёт HTTP-приёмник: --audit-url, AUDIT_URL; пустое значение отключает приёмник.
	AuditURL string
}

// Parse разбирает args с приоритетом: умолчания, JSON, явно заданные флаги, окружение.
// Путь к JSON задаётся через -c/-config; CONFIG переопределяет оба флага.
// STORE_FILE имеет приоритет над совместимым именем FILE_STORAGE_PATH.
// Некорректные значения STORE_INTERVAL и RESTORE в окружении игнорируются.
// Непустой TrustedSubnet проверяется как IPv4 или IPv6 CIDR после объединения источников.
func Parse(args []string) (Config, error) {
	cfg := defaultConfig()
	flags := defaultConfig()
	var configPath string
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	fs.StringVar(&flags.Key, "k", "", "key for hash signing")
	fs.StringVar(&flags.CryptoKey, "crypto-key", "", "path to RSA private key PEM file")
	fs.StringVar(&flags.TrustedSubnet, "t", "", "trusted agent subnet in CIDR notation (empty disables restriction)")
	fs.StringVar(&flags.Addr, "a", cfg.Addr, "server address")
	fs.StringVar(&flags.GRPCAddr, "grpc-address", "", "gRPC listen address (empty disables gRPC)")
	fs.Func("i", "interval in seconds for saving metrics to file (default 300)", func(value string) error {
		interval, err := ParseSeconds(value)
		if err != nil {
			return err
		}
		flags.StoreInterval = interval
		return nil
	})
	fs.StringVar(&flags.FileStoragePath, "f", cfg.FileStoragePath, "path to file for storing metrics")
	fs.BoolVar(&flags.Restore, "r", cfg.Restore, "restore metrics from file on startup")
	fs.StringVar(&flags.DatabaseDSN, "d", "", "database DSN")
	fs.StringVar(&flags.AuditFile, "audit-file", "", "path to audit log file (empty disables file audit)")
	fs.StringVar(&flags.AuditURL, "audit-url", "", "audit receiver URL (empty disables HTTP audit)")
	fs.StringVar(&configPath, "c", "", "path to JSON configuration file")
	fs.StringVar(&configPath, "config", "", "path to JSON configuration file (alias for -c)")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected positional arguments: %q", fs.Args())
	}
	if path, ok := os.LookupEnv("CONFIG"); ok {
		configPath = path
	}
	if configPath != "" {
		if err := loadServerJSON(configPath, &cfg); err != nil {
			return Config{}, err
		}
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "a":
			cfg.Addr = flags.Addr
		case "grpc-address":
			cfg.GRPCAddr = flags.GRPCAddr
		case "i":
			cfg.StoreInterval = flags.StoreInterval
		case "f":
			cfg.FileStoragePath = flags.FileStoragePath
		case "r":
			cfg.Restore = flags.Restore
		case "d":
			cfg.DatabaseDSN = flags.DatabaseDSN
		case "k":
			cfg.Key = flags.Key
		case "crypto-key":
			cfg.CryptoKey = flags.CryptoKey
		case "t":
			cfg.TrustedSubnet = flags.TrustedSubnet
		case "audit-file":
			cfg.AuditFile = flags.AuditFile
		case "audit-url":
			cfg.AuditURL = flags.AuditURL
		}
	})
	applyServerEnv(&cfg)
	if cfg.TrustedSubnet != "" {
		if _, _, err := net.ParseCIDR(cfg.TrustedSubnet); err != nil {
			return Config{}, fmt.Errorf("parse trusted_subnet: %w", err)
		}
	}
	return cfg, nil
}

func defaultConfig() Config {
	return Config{
		Addr:            "localhost:8080",
		StoreInterval:   300 * time.Second,
		FileStoragePath: "/tmp/metrics-db.json",
		Restore:         true,
	}
}

type serverJSON struct {
	Addr            *string `json:"address"`
	GRPCAddr        *string `json:"grpc_address"`
	StoreInterval   *string `json:"store_interval"`
	FileStoragePath *string `json:"store_file"`
	Restore         *bool   `json:"restore"`
	DatabaseDSN     *string `json:"database_dsn"`
	Key             *string `json:"key"`
	CryptoKey       *string `json:"crypto_key"`
	TrustedSubnet   *string `json:"trusted_subnet"`
	AuditFile       *string `json:"audit_file"`
	AuditURL        *string `json:"audit_url"`
}

func loadServerJSON(path string, cfg *Config) error {
	var file serverJSON
	if err := ReadJSON(path, &file); err != nil {
		return err
	}
	if file.Addr != nil {
		cfg.Addr = *file.Addr
	}
	if file.GRPCAddr != nil {
		cfg.GRPCAddr = *file.GRPCAddr
	}
	if file.StoreInterval != nil {
		interval, err := time.ParseDuration(*file.StoreInterval)
		if err != nil {
			return fmt.Errorf("parse store_interval in config file %q: %w", path, err)
		}
		cfg.StoreInterval = interval
	}
	if file.FileStoragePath != nil {
		cfg.FileStoragePath = *file.FileStoragePath
	}
	if file.Restore != nil {
		cfg.Restore = *file.Restore
	}
	if file.DatabaseDSN != nil {
		cfg.DatabaseDSN = *file.DatabaseDSN
	}
	if file.Key != nil {
		cfg.Key = *file.Key
	}
	if file.CryptoKey != nil {
		cfg.CryptoKey = *file.CryptoKey
	}
	if file.TrustedSubnet != nil {
		cfg.TrustedSubnet = *file.TrustedSubnet
	}
	if file.AuditFile != nil {
		cfg.AuditFile = *file.AuditFile
	}
	if file.AuditURL != nil {
		cfg.AuditURL = *file.AuditURL
	}
	return nil
}

func applyServerEnv(cfg *Config) {
	if envAddr, ok := os.LookupEnv("ADDRESS"); ok {
		cfg.Addr = envAddr
	}
	if envAddr, ok := os.LookupEnv("GRPC_ADDRESS"); ok {
		cfg.GRPCAddr = envAddr
	}
	if envInterval, ok := os.LookupEnv("STORE_INTERVAL"); ok {
		if v, err := ParseSeconds(envInterval); err == nil {
			cfg.StoreInterval = v
		}
	}
	if envPath, ok := os.LookupEnv("FILE_STORAGE_PATH"); ok {
		cfg.FileStoragePath = envPath
	}
	if envPath, ok := os.LookupEnv("STORE_FILE"); ok {
		cfg.FileStoragePath = envPath
	}
	if envRestore, ok := os.LookupEnv("RESTORE"); ok {
		if v, err := strconv.ParseBool(envRestore); err == nil {
			cfg.Restore = v
		}
	}

	if envDSN, ok := os.LookupEnv("DATABASE_DSN"); ok {
		cfg.DatabaseDSN = envDSN
	}
	if envKey, ok := os.LookupEnv("KEY"); ok {
		cfg.Key = envKey
	}
	if envKey, ok := os.LookupEnv("CRYPTO_KEY"); ok {
		cfg.CryptoKey = envKey
	}
	if envSubnet, ok := os.LookupEnv("TRUSTED_SUBNET"); ok {
		cfg.TrustedSubnet = envSubnet
	}
	if envFile, ok := os.LookupEnv("AUDIT_FILE"); ok {
		cfg.AuditFile = envFile
	}
	if envURL, ok := os.LookupEnv("AUDIT_URL"); ok {
		cfg.AuditURL = envURL
	}
}
