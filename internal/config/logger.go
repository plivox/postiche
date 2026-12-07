package config

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/rs/zerolog"
)

// NewLogger builds the logger. The log file, if any, stays open for the life
// of the process.
func NewLogger(cfg LogConfig) (zerolog.Logger, error) {
	level, err := zerolog.ParseLevel(cfg.Level)
	if err != nil {
		return zerolog.Logger{}, fmt.Errorf("log level: %w", err)
	}

	zerolog.SetGlobalLevel(level)

	var writers []io.Writer

	if cfg.Console.Enabled {
		if cfg.Console.JSON {
			writers = append(writers, os.Stdout)
		} else {
			writers = append(writers, zerolog.ConsoleWriter{
				Out:        os.Stdout,
				NoColor:    !cfg.Console.Color,
				TimeFormat: time.RFC3339,
			})
		}
	}

	if cfg.File.Path != "" {
		file, err := os.OpenFile(
			cfg.File.Path,
			os.O_WRONLY|os.O_CREATE|os.O_APPEND,
			0o644,
		)
		if err != nil {
			return zerolog.Logger{}, fmt.Errorf("log file: %w", err)
		}

		if cfg.File.JSON {
			writers = append(writers, file)
		} else {
			writers = append(writers, zerolog.ConsoleWriter{
				Out:        file,
				NoColor:    true,
				TimeFormat: time.RFC3339,
			})
		}
	}

	return zerolog.New(zerolog.MultiLevelWriter(writers...)).
		With().
		Timestamp().
		Logger(), nil
}
