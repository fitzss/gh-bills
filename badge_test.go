package main

import (
	"testing"
)

func TestBadge(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{"repo success", []string{"repo", "fitzss/gh-bills"}, false},
		{"pr success", []string{"pr", "fitzss/gh-bills#4"}, false},
		{"contributor success", []string{"contributor", "fitzss"}, false},
		{"work success", []string{"work", "gbw_5bdd2ea491e76638"}, false},
		{"work invalid", []string{"work", "invalid_id"}, true},
		{"repo invalid", []string{"repo", "invalid"}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := runBadge(tt.args)
			if (err != nil) != tt.wantErr {
				t.Errorf("runBadge() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
