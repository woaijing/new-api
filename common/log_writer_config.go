package common

import (
	"path/filepath"
	"time"
)

type LogWriterConfig struct {
	Enabled   bool
	Capacity  int
	BatchSize int
	Interval  time.Duration
	Workers   int
	SpoolDir  string
}

func GetLogWriterConfig() LogWriterConfig {
	capacity := max(1, GetEnvOrDefault("LOG_WRITER_QUEUE_CAPACITY", 12000))
	return LogWriterConfig{
		Enabled:   GetEnvOrDefaultBool("LOG_WRITER_BATCH_ENABLED", true),
		Capacity:  capacity,
		BatchSize: min(500, max(1, GetEnvOrDefault("LOG_WRITER_BATCH_SIZE", 250))),
		Interval:  time.Duration(min(60000, max(1, GetEnvOrDefault("LOG_WRITER_FLUSH_MS", 250)))) * time.Millisecond,
		Workers:   min(capacity, min(64, max(1, GetEnvOrDefault("LOG_WRITER_WORKERS", 2)))),
		SpoolDir:  GetEnvOrDefaultString("LOG_WRITER_SPOOL_DIR", filepath.Join(*LogDir, "relay-spool")),
	}
}
