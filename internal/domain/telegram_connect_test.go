package domain

import (
	"encoding/json"
	"testing"
	"time"
)

func TestConnectStateJSON(t *testing.T) {
	expires := time.Date(2026, 12, 1, 10, 0, 30, 0, time.UTC)

	tests := []struct {
		name  string
		state ConnectState
		want  string
	}{
		{
			name:  "idle has only state",
			state: ConnectState{State: ConnectStateIdle},
			want:  `{"state":"idle"}`,
		},
		{
			name: "waiting_qr with qr_url and expires_at",
			state: ConnectState{
				State:     ConnectStateWaitingQR,
				QRURL:     "tg://login?token=AQID",
				ExpiresAt: &expires,
			},
			want: `{"state":"waiting_qr","qr_url":"tg://login?token=AQID","expires_at":"2026-12-01T10:00:30Z"}`,
		},
		{
			name: "flood_wait error with retry_after",
			state: ConnectState{
				State:      ConnectStateError,
				Error:      ConnectErrorFloodWait,
				RetryAfter: 42,
			},
			want: `{"state":"error","error":"flood_wait","retry_after":42}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.state)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if string(got) != tt.want {
				t.Fatalf("json = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestConnectStateNameTerminal(t *testing.T) {
	cases := map[ConnectStateName]bool{
		ConnectStateIdle:         false,
		ConnectStateWaitingQR:    false,
		ConnectStateCodeRequired: false,
		ConnectState2FARequired:  false,
		ConnectStateActive:       true,
		ConnectStateError:        true,
		ConnectStateCanceled:     true,
	}
	for state, want := range cases {
		if got := state.Terminal(); got != want {
			t.Errorf("%q.Terminal() = %v, want %v", state, got, want)
		}
	}
}

func TestConnectModeValid(t *testing.T) {
	cases := map[ConnectMode]bool{
		ConnectModeQR:    true,
		ConnectModePhone: true,
		"":               false,
		"sms":            false,
		"QR":             false,
	}
	for mode, want := range cases {
		if got := mode.Valid(); got != want {
			t.Errorf("%q.Valid() = %v, want %v", mode, got, want)
		}
	}
}
