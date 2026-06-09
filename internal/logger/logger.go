package logger

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"sync"
	"time"
)

type Logger struct {
	mu     sync.Mutex
	file   *os.File
	writer io.Writer
	format string
}

type logEntry struct {
	Time  string `json:"time"`
	Level string `json:"level"`
	Msg   string `json:"msg"`
	Extra any    `json:"extra,omitempty"`
}

func NewLogger(logFile, format string) *Logger {
	l := &Logger{format: format, writer: os.Stderr}

	if logFile != "" {
		f, err := os.Create(logFile)
		if err != nil {
			log.Printf("WARNING - Failed to open log file %s: %v", logFile, err)
		} else {
			l.file = f
			l.writer = io.MultiWriter(os.Stderr, f)
		}
	}

	return l
}

func (l *Logger) Info(message string, fields ...interface{}) {
	l.log("INFO", message, fields...)
}

func (l *Logger) Warn(message string, fields ...interface{}) {
	l.log("WARNING", message, fields...)
}

func (l *Logger) Error(message string, fields ...interface{}) {
	l.log("ERROR", message, fields...)
}

func (l *Logger) Debug(message string, fields ...interface{}) {
	l.log("DEBUG", message, fields...)
}

func (l *Logger) Sync() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		l.file.Sync()
	}
}

func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		l.file.Close()
		l.file = nil
	}
}

func (l *Logger) log(level, message string, fields ...interface{}) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.format == "json" {
		l.logJSON(level, message, fields...)
	} else {
		l.logText(level, message, fields...)
	}
}

func (l *Logger) logText(level, message string, fields ...interface{}) {
	var line string
	if len(fields) > 0 {
		line = fmt.Sprintf("%s - %s: ", level, message)
		for i := 0; i < len(fields)-1; i += 2 {
			line += fmt.Sprintf("%v=%v ", fields[i], fields[i+1])
		}
		if len(fields)%2 == 1 {
			line += fmt.Sprintf("unknown=%v", fields[len(fields)-1])
		}
	} else {
		line = fmt.Sprintf("%s - %s", level, message)
	}
	fmt.Fprintln(l.writer, line)
}

func (l *Logger) logJSON(level, message string, fields ...interface{}) {
	entry := logEntry{
		Time:  time.Now().UTC().Format(time.RFC3339),
		Level: level,
		Msg:   message,
	}

	if len(fields) > 0 {
		extra := make(map[string]interface{})
		for i := 0; i < len(fields)-1; i += 2 {
			if key, ok := fields[i].(string); ok {
				extra[key] = fields[i+1]
			}
		}
		if len(fields)%2 == 1 {
			extra["unknown"] = fields[len(fields)-1]
		}
		if len(extra) > 0 {
			entry.Extra = extra
		}
	}

	data, _ := json.Marshal(entry)
	fmt.Fprintln(l.writer, string(data))
}
