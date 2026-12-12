package sim

import (
	"github.com/kraconst/GO_server/internal/domain"
	"testing"
	"time"
)

func TestPersonaScripts(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	profiles := Personas()
	if len(profiles) != 5 {
		t.Fatal(len(profiles))
	}
	for _, p := range profiles {
		for i := range p.Scenarios {
			msgs, err := p.ScriptHistory(i, 5, now, 4*time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			for j, m := range msgs {
				if m.SentAt.After(now) || m.SentAt.Before(now.Add(-5*24*time.Hour)) {
					t.Fatal(p.Key, m)
				}
				if j > 0 {
					prev := msgs[j-1]
					delay := m.SentAt.Sub(prev.SentAt)
					if delay <= 0 || m.TelegramMessageID <= prev.TelegramMessageID {
						t.Fatal(p.Key, m)
					}
					if m.Direction == domain.MessageDirectionOut && (delay < p.MinDelay || delay > p.MaxDelay) {
						t.Fatal(p.Key, delay)
					}
				}
			}
			last := msgs[len(msgs)-1]
			if p.Key == "ghoster" && (last.Direction != domain.MessageDirectionIn || now.Sub(last.SentAt) <= 4*time.Hour) {
				t.Fatal(last)
			}
		}
	}
}

func TestWindowAndGhostThreshold(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	p := Personas()[2]
	for _, days := range []int{2, 5, 30} {
		msgs, err := p.ScriptHistory(1, days, now, 23*time.Hour+59*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !msgs[0].SentAt.Equal(now.AddDate(0, 0, -days)) {
			t.Fatal(days, msgs[0])
		}
	}
	if _, err := p.ScriptHistory(0, 1, now, 24*time.Hour); err == nil {
		t.Fatal("expected incompatible threshold error")
	}
}
