package config

import (
	"testing"
	"time"
)

func TestParseSeconds(t *testing.T) {
	for _, tt := range []struct {
		input string
		want  time.Duration
	}{
		{input: "0"},
		{input: "7", want: 7 * time.Second},
		{input: "-1", want: -time.Second},
		{input: "9223372036", want: 9223372036 * time.Second},
		{input: "-9223372036", want: -9223372036 * time.Second},
	} {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseSeconds(tt.input)
			if err != nil || got != tt.want {
				t.Fatalf("ParseSeconds(%q) = %v, %v; want %v", tt.input, got, err, tt.want)
			}
		})
	}
	for _, input := range []string{"", "0.5", "1s", "9223372037", "-9223372037", "999999999999999999999"} {
		t.Run("invalid "+input, func(t *testing.T) {
			if _, err := ParseSeconds(input); err == nil {
				t.Fatalf("ParseSeconds(%q) returned no error", input)
			}
		})
	}
}
