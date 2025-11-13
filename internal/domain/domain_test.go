package domain

import (
	"testing"
)

func TestParseHM(t *testing.T) {
	h, m := ParseHM("08:30")
	if h != 8 || m != 30 { t.Fatalf("expected 8:30 got %d:%d", h, m) }

	h, m = ParseHM("25:99") // clamps
	if h != 1 || m != 39 { t.Fatalf("expected 1:39 got %d:%d", h, m) }

	h, m = ParseHM("bad")
	if h != 0 || m != 0 { t.Fatalf("expected 0:0 got %d:%d", h, m) }
}

func TestValidateWindows(t *testing.T) {
	// valid simple
	wins := []Window{{Days: "1-5", Start: "08:00", End: "20:00"}}
	if err := ValidateWindows(wins); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// wrap-around overnight
	wins = []Window{{Days: "5-0", Start: "22:00", End: "06:00"}}
	if err := ValidateWindows(wins); err != nil {
		t.Fatalf("unexpected error on wrap: %v", err)
	}
	// invalid overlap on same day
	wins = []Window{{Days: "1", Start: "08:00", End: "10:00"}, {Days: "1", Start: "09:30", End: "11:00"}}
	if err := ValidateWindows(wins); err == nil {
		t.Fatalf("expected overlap error, got nil")
	}
	// bad time format
	wins = []Window{{Days: "*", Start: "8:00", End: "10:00"}}
	if err := ValidateWindows(wins); err == nil {
		t.Fatalf("expected bad time error, got nil")
	}
}
