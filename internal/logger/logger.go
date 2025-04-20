package logger

import (
	"fmt"
	"log"
)

// Logger структура для роботи з логами
type Logger struct {
	// Тут можна додавати інші властивості, наприклад, рівень логування
}

// NewLogger створює новий екземпляр логера
func NewLogger() *Logger {
	return &Logger{}
}

// Info логує інформаційні повідомлення з ключ-значення парами
func (l *Logger) Info(message string, fields ...interface{}) {
	l.log("INFO", message, fields...)
}

// Info логує інформаційні повідомлення з ключ-значення парами
func (l *Logger) Warn(message string, fields ...interface{}) {
	l.log("WARNING", message, fields...)
}

// Error логує помилки з ключ-значення парами
func (l *Logger) Error(message string, fields ...interface{}) {
	l.log("ERROR", message, fields...)
}

// Debug логує повідомлення для налагодження з ключ-значення парами
func (l *Logger) Debug(message string, fields ...interface{}) {
	l.log("DEBUG", message, fields...)
}

// log форматує повідомлення і виводить в лог
func (l *Logger) log(level, message string, fields ...interface{}) {
	// Формуємо повідомлення з полями
	var logMessage string
	if len(fields) > 0 {
		logMessage = fmt.Sprintf("%s - %s: ", level, message)
		for i := 0; i < len(fields); i += 2 {
			key := fields[i]
			value := fields[i+1]
			logMessage += fmt.Sprintf("%s=%v ", key, value)
		}
	} else {
		logMessage = fmt.Sprintf("%s - %s", level, message)
	}

	// Виведення в консоль або лог файл (за потреби)
	log.Println(logMessage)
}

func init() {
	// Для виведення логів у файл або зміни налаштувань можна додати тут ініціалізацію.
	// Наприклад, можна записувати в файл:
	// f, err := os.OpenFile("app.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	// if err == nil {
	// 	log.SetOutput(f)
	// }
}
