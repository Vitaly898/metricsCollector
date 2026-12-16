package config

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

// ParseSeconds переводит целое число секунд из флага или окружения в time.Duration.
// Дробные значения, единицы измерения и переполнение возвращают ошибку.
func ParseSeconds(value string) (time.Duration, error) {
	seconds, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse seconds: %w", err)
	}
	if seconds > math.MaxInt64/int64(time.Second) || seconds < math.MinInt64/int64(time.Second) {
		return 0, fmt.Errorf("seconds %q overflow time.Duration", value)
	}
	return time.Duration(seconds) * time.Second, nil
}
