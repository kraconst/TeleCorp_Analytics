package sim

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

var clientTestBase = time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)

func clientTestAt(sec int) time.Time {
	return clientTestBase.Add(time.Duration(sec) * time.Second)
}

func clientTestMsg(id int64, sec int, dir domain.MessageDirection) domain.Message {
	return domain.Message{TelegramMessageID: id, Direction: dir, Text: "text", SentAt: clientTestAt(sec)}
}

func clientTestMedia(m domain.MediaType) *domain.MediaType {
	return &m
}

// clientTestDialogs returns a valid account: user 10 with three messages,
// user 20 with a given LastMessageAt and no messages.
func clientTestDialogs() []Dialog {
	photo := clientTestMsg(3, 30, domain.MessageDirectionIn)
	photo.MediaType = clientTestMedia(domain.MediaTypePhoto)
	return []Dialog{
		{
			Meta: usecase.TelegramDialog{TelegramUserID: 10, Name: "Alice", Username: "alice", UnreadCount: 1},
			Messages: []domain.Message{
				clientTestMsg(1, 10, domain.MessageDirectionIn),
				clientTestMsg(2, 20, domain.MessageDirectionOut),
				photo,
			},
		},
		{
			Meta: usecase.TelegramDialog{TelegramUserID: 20, Name: "Bob", LastMessageAt: clientTestAt(5)},
		},
	}
}

func clientTestNew(t *testing.T) *Client {
	t.Helper()
	c := NewClient()
	if err := c.SetAccount(1, 1, clientTestDialogs()); err != nil {
		t.Fatalf("SetAccount: %v", err)
	}
	return c
}

// clientTestView is the observable state of an account: listed dialogs and the
// full history of each dialog.
type clientTestView struct {
	Dialogs []usecase.TelegramDialog
	History map[int64][]domain.Message
}

func clientTestSnapshot(t *testing.T, c *Client, companyID, accountID int64) clientTestView {
	t.Helper()
	var view clientTestView
	err := c.WithAccount(t.Context(), companyID, accountID, func(ctx context.Context, r usecase.TelegramAccountReader) error {
		dialogs, err := r.ListDialogs(ctx)
		if err != nil {
			return err
		}
		view.Dialogs = dialogs
		view.History = make(map[int64][]domain.Message, len(dialogs))
		for _, d := range dialogs {
			history, err := r.ListHistory(ctx, d, 0)
			if err != nil {
				return err
			}
			view.History[d.TelegramUserID] = history
		}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot WithAccount(%d, %d): %v", companyID, accountID, err)
	}
	return view
}

func clientTestIDs(messages []domain.Message) []int64 {
	ids := make([]int64, 0, len(messages))
	for _, m := range messages {
		ids = append(ids, m.TelegramMessageID)
	}
	return ids
}

func clientTestUserIDs(dialogs []usecase.TelegramDialog) []int64 {
	ids := make([]int64, 0, len(dialogs))
	for _, d := range dialogs {
		ids = append(ids, d.TelegramUserID)
	}
	return ids
}

func TestClientListHistory(t *testing.T) {
	dialogs := clientTestDialogs()
	for i := range dialogs[0].Messages {
		dialogs[0].Messages[i].ID = 100 + int64(i)
		dialogs[0].Messages[i].ChatID = 7
	}
	c := NewClient()
	if err := c.SetAccount(1, 1, dialogs); err != nil {
		t.Fatalf("SetAccount: %v", err)
	}

	tests := []struct {
		name    string
		userID  int64
		afterID int64
		want    []int64
	}{
		{name: "all from zero", userID: 10, afterID: 0, want: []int64{1, 2, 3}},
		{name: "strictly after", userID: 10, afterID: 1, want: []int64{2, 3}},
		{name: "after last", userID: 10, afterID: 3, want: []int64{}},
		{name: "beyond last", userID: 10, afterID: 1000, want: []int64{}},
		{name: "max int32", userID: 10, afterID: math.MaxInt32, want: []int64{}},
		{name: "dialog without messages", userID: 20, afterID: 0, want: []int64{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := c.WithAccount(t.Context(), 1, 1, func(ctx context.Context, r usecase.TelegramAccountReader) error {
				if _, err := r.ListDialogs(ctx); err != nil {
					return err
				}
				got, err := r.ListHistory(ctx, usecase.TelegramDialog{TelegramUserID: tt.userID}, tt.afterID)
				if err != nil {
					return err
				}
				if got == nil {
					t.Fatal("ListHistory returned nil slice")
				}
				if ids := clientTestIDs(got); !reflect.DeepEqual(ids, tt.want) {
					t.Fatalf("ids = %v, want %v", ids, tt.want)
				}
				for _, m := range got {
					if m.ID != 0 || m.ChatID != 0 {
						t.Fatalf("message %d has ID=%d ChatID=%d, want zeros", m.TelegramMessageID, m.ID, m.ChatID)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatalf("WithAccount: %v", err)
			}
		})
	}
}

func TestClientListHistoryErrors(t *testing.T) {
	c := clientTestNew(t)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	tests := []struct {
		name    string
		list    bool
		ctx     context.Context
		userID  int64
		afterID int64
		wantErr error
	}{
		{name: "negative afterID", list: true, userID: 10, afterID: -1, wantErr: domain.ErrValidation},
		{name: "afterID above int32", list: true, userID: 10, afterID: math.MaxInt32 + 1, wantErr: domain.ErrValidation},
		{name: "dialog not listed by this reader", list: false, userID: 10, afterID: 0, wantErr: domain.ErrValidation},
		{name: "unknown dialog", list: true, userID: 999, afterID: 0, wantErr: domain.ErrValidation},
		{name: "canceled context", list: true, ctx: canceled, userID: 10, afterID: 0, wantErr: context.Canceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := c.WithAccount(t.Context(), 1, 1, func(ctx context.Context, r usecase.TelegramAccountReader) error {
				if tt.list {
					if _, err := r.ListDialogs(ctx); err != nil {
						return err
					}
				}
				callCtx := ctx
				if tt.ctx != nil {
					callCtx = tt.ctx
				}
				got, err := r.ListHistory(callCtx, usecase.TelegramDialog{TelegramUserID: tt.userID}, tt.afterID)
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if got != nil {
					t.Fatalf("got %v on error, want nil", got)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("WithAccount: %v", err)
			}
		})
	}
}

func TestClientListDialogs(t *testing.T) {
	tests := []struct {
		name     string
		dialogs  []Dialog
		wantIDs  []int64
		wantLast map[int64]time.Time
	}{
		{
			name:     "empty account",
			dialogs:  nil,
			wantIDs:  []int64{},
			wantLast: map[int64]time.Time{},
		},
		{
			name: "desc by LastMessageAt, ties by user ID asc, zero falls back to last message",
			dialogs: []Dialog{
				{Meta: usecase.TelegramDialog{TelegramUserID: 30, LastMessageAt: clientTestAt(100)}},
				{Meta: usecase.TelegramDialog{TelegramUserID: 5}, Messages: []domain.Message{
					clientTestMsg(1, 50, domain.MessageDirectionIn),
					clientTestMsg(9, 100, domain.MessageDirectionOut),
				}},
				{Meta: usecase.TelegramDialog{TelegramUserID: 7, LastMessageAt: clientTestAt(200)}},
				{Meta: usecase.TelegramDialog{TelegramUserID: 3}},
				{Meta: usecase.TelegramDialog{TelegramUserID: 1, LastMessageAt: clientTestAt(100)}},
			},
			wantIDs: []int64{7, 1, 5, 30, 3},
			wantLast: map[int64]time.Time{
				7: clientTestAt(200), 1: clientTestAt(100), 5: clientTestAt(100), 30: clientTestAt(100), 3: {},
			},
		},
		{
			name: "given LastMessageAt wins over messages",
			dialogs: []Dialog{
				{Meta: usecase.TelegramDialog{TelegramUserID: 2, LastMessageAt: clientTestAt(1)}, Messages: []domain.Message{
					clientTestMsg(1, 50, domain.MessageDirectionIn),
				}},
				{Meta: usecase.TelegramDialog{TelegramUserID: 4}, Messages: []domain.Message{
					clientTestMsg(1, 20, domain.MessageDirectionIn),
				}},
			},
			wantIDs:  []int64{4, 2},
			wantLast: map[int64]time.Time{2: clientTestAt(1), 4: clientTestAt(20)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewClient()
			if err := c.SetAccount(1, 1, tt.dialogs); err != nil {
				t.Fatalf("SetAccount: %v", err)
			}
			err := c.WithAccount(t.Context(), 1, 1, func(ctx context.Context, r usecase.TelegramAccountReader) error {
				got, err := r.ListDialogs(ctx)
				if err != nil {
					return err
				}
				if got == nil {
					t.Fatal("ListDialogs returned nil slice")
				}
				if ids := clientTestUserIDs(got); !reflect.DeepEqual(ids, tt.wantIDs) {
					t.Fatalf("order = %v, want %v", ids, tt.wantIDs)
				}
				for _, d := range got {
					if want := tt.wantLast[d.TelegramUserID]; !d.LastMessageAt.Equal(want) {
						t.Fatalf("user %d LastMessageAt = %v, want %v", d.TelegramUserID, d.LastMessageAt, want)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatalf("WithAccount: %v", err)
			}
		})
	}

	t.Run("canceled context", func(t *testing.T) {
		c := clientTestNew(t)
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		err := c.WithAccount(t.Context(), 1, 1, func(_ context.Context, r usecase.TelegramAccountReader) error {
			got, err := r.ListDialogs(canceled)
			if !errors.Is(err, context.Canceled) || got != nil {
				t.Fatalf("ListDialogs = %v, %v; want nil, context.Canceled", got, err)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("WithAccount: %v", err)
		}
	})

	t.Run("metadata copied", func(t *testing.T) {
		c := clientTestNew(t)
		view := clientTestSnapshot(t, c, 1, 1)
		alice := view.Dialogs[0]
		if alice.TelegramUserID != 10 || alice.Name != "Alice" || alice.Username != "alice" || alice.UnreadCount != 1 {
			t.Fatalf("dialog metadata = %+v", alice)
		}
	})
}

func TestClientDeepCopy(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, c *Client)
	}{
		{
			name: "returned history and MediaType",
			mutate: func(t *testing.T, c *Client) {
				view := clientTestSnapshot(t, c, 1, 1)
				history := view.History[10]
				*history[2].MediaType = domain.MediaTypeVoice
				history[2].MediaType = nil
				history[0].Text = "changed"
				history[1].TelegramMessageID = 77
			},
		},
		{
			name: "returned dialogs",
			mutate: func(t *testing.T, c *Client) {
				view := clientTestSnapshot(t, c, 1, 1)
				view.Dialogs[0].Name = "changed"
				view.Dialogs[1].UnreadCount = 99
				view.Dialogs[1].LastMessageAt = time.Time{}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := clientTestNew(t)
			before := clientTestSnapshot(t, c, 1, 1)
			tt.mutate(t, c)
			if after := clientTestSnapshot(t, c, 1, 1); !reflect.DeepEqual(after, before) {
				t.Fatalf("client data changed:\nbefore %+v\nafter  %+v", before, after)
			}
		})
	}

	t.Run("input of SetAccount", func(t *testing.T) {
		dialogs := clientTestDialogs()
		c := NewClient()
		if err := c.SetAccount(1, 1, dialogs); err != nil {
			t.Fatalf("SetAccount: %v", err)
		}
		before := clientTestSnapshot(t, c, 1, 1)
		*dialogs[0].Messages[2].MediaType = domain.MediaTypeDocument
		dialogs[0].Messages[0].Text = "changed"
		dialogs[0].Meta.Name = "changed"
		dialogs[1].Meta.TelegramUserID = 21
		if after := clientTestSnapshot(t, c, 1, 1); !reflect.DeepEqual(after, before) {
			t.Fatalf("client data changed:\nbefore %+v\nafter  %+v", before, after)
		}
	})

	t.Run("input of AppendMessages", func(t *testing.T) {
		c := clientTestNew(t)
		added := []domain.Message{clientTestMsg(4, 40, domain.MessageDirectionOut)}
		added[0].MediaType = clientTestMedia(domain.MediaTypeVoice)
		if err := c.AppendMessages(1, 1, 10, added); err != nil {
			t.Fatalf("AppendMessages: %v", err)
		}
		before := clientTestSnapshot(t, c, 1, 1)
		*added[0].MediaType = domain.MediaTypePhoto
		added[0].Text = "changed"
		if after := clientTestSnapshot(t, c, 1, 1); !reflect.DeepEqual(after, before) {
			t.Fatalf("client data changed:\nbefore %+v\nafter  %+v", before, after)
		}
	})
}

func TestClientSetAccountValidation(t *testing.T) {
	withMessages := func(msgs ...domain.Message) []Dialog {
		return []Dialog{{Meta: usecase.TelegramDialog{TelegramUserID: 50}, Messages: msgs}}
	}
	in := domain.MessageDirectionIn

	tests := []struct {
		name      string
		companyID int64
		accountID int64
		dialogs   []Dialog
	}{
		{name: "zero company", companyID: 0, accountID: 1, dialogs: nil},
		{name: "negative company", companyID: -1, accountID: 1, dialogs: nil},
		{name: "zero account", companyID: 1, accountID: 0, dialogs: nil},
		{name: "zero telegram user", companyID: 1, accountID: 1, dialogs: []Dialog{{Meta: usecase.TelegramDialog{TelegramUserID: 0}}}},
		{name: "negative telegram user", companyID: 1, accountID: 1, dialogs: []Dialog{{Meta: usecase.TelegramDialog{TelegramUserID: -5}}}},
		{name: "duplicate telegram user", companyID: 1, accountID: 1, dialogs: []Dialog{
			{Meta: usecase.TelegramDialog{TelegramUserID: 50}},
			{Meta: usecase.TelegramDialog{TelegramUserID: 50}},
		}},
		{name: "negative unread", companyID: 1, accountID: 1, dialogs: []Dialog{{Meta: usecase.TelegramDialog{TelegramUserID: 50, UnreadCount: -1}}}},
		{name: "message id zero", companyID: 1, accountID: 1, dialogs: withMessages(clientTestMsg(0, 1, in))},
		{name: "message id above int32", companyID: 1, accountID: 1, dialogs: withMessages(clientTestMsg(math.MaxInt32+1, 1, in))},
		{name: "equal ids", companyID: 1, accountID: 1, dialogs: withMessages(clientTestMsg(2, 1, in), clientTestMsg(2, 2, in))},
		{name: "decreasing ids", companyID: 1, accountID: 1, dialogs: withMessages(clientTestMsg(3, 1, in), clientTestMsg(2, 2, in))},
		{name: "equal sent_at", companyID: 1, accountID: 1, dialogs: withMessages(clientTestMsg(1, 1, in), clientTestMsg(2, 1, in))},
		{name: "decreasing sent_at", companyID: 1, accountID: 1, dialogs: withMessages(clientTestMsg(1, 2, in), clientTestMsg(2, 1, in))},
		{name: "zero sent_at", companyID: 1, accountID: 1, dialogs: withMessages(domain.Message{TelegramMessageID: 1, Direction: in})},
		{name: "empty direction", companyID: 1, accountID: 1, dialogs: withMessages(clientTestMsg(1, 1, ""))},
		{name: "unknown direction", companyID: 1, accountID: 1, dialogs: withMessages(clientTestMsg(1, 1, "both"))},
		{name: "valid dialog before invalid one", companyID: 1, accountID: 1, dialogs: append(withMessages(clientTestMsg(1, 1, in)),
			Dialog{Meta: usecase.TelegramDialog{TelegramUserID: 60}, Messages: []domain.Message{clientTestMsg(1, 1, "x")}})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := clientTestNew(t)
			before := clientTestSnapshot(t, c, 1, 1)
			err := c.SetAccount(tt.companyID, tt.accountID, tt.dialogs)
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
			if after := clientTestSnapshot(t, c, 1, 1); !reflect.DeepEqual(after, before) {
				t.Fatalf("account data changed:\nbefore %+v\nafter  %+v", before, after)
			}
		})
	}
}

func TestClientSetAccountReplaces(t *testing.T) {
	c := clientTestNew(t)
	if err := c.SetAccount(1, 1, []Dialog{}); err != nil {
		t.Fatalf("SetAccount: %v", err)
	}
	view := clientTestSnapshot(t, c, 1, 1)
	if view.Dialogs == nil || len(view.Dialogs) != 0 {
		t.Fatalf("dialogs = %#v, want empty non-nil", view.Dialogs)
	}
	if err := c.SetAccount(1, 1, []Dialog{{Meta: usecase.TelegramDialog{TelegramUserID: 99}}}); err != nil {
		t.Fatalf("SetAccount: %v", err)
	}
	if ids := clientTestUserIDs(clientTestSnapshot(t, c, 1, 1).Dialogs); !reflect.DeepEqual(ids, []int64{99}) {
		t.Fatalf("dialogs = %v, want [99]", ids)
	}
}

func TestClientAppendMessages(t *testing.T) {
	c := clientTestNew(t)
	added := []domain.Message{
		clientTestMsg(10, 300, domain.MessageDirectionOut),
		clientTestMsg(11, 400, domain.MessageDirectionIn),
	}
	if err := c.AppendMessages(1, 1, 10, added); err != nil {
		t.Fatalf("AppendMessages(10): %v", err)
	}
	if err := c.AppendMessages(1, 1, 20, []domain.Message{clientTestMsg(1, 500, domain.MessageDirectionIn)}); err != nil {
		t.Fatalf("AppendMessages(20): %v", err)
	}
	if err := c.AppendMessages(1, 1, 10, nil); err != nil {
		t.Fatalf("AppendMessages(empty): %v", err)
	}

	view := clientTestSnapshot(t, c, 1, 1)
	if ids := clientTestIDs(view.History[10]); !reflect.DeepEqual(ids, []int64{1, 2, 3, 10, 11}) {
		t.Fatalf("history 10 = %v", ids)
	}
	if ids := clientTestIDs(view.History[20]); !reflect.DeepEqual(ids, []int64{1}) {
		t.Fatalf("history 20 = %v", ids)
	}
	last := map[int64]time.Time{}
	for _, d := range view.Dialogs {
		last[d.TelegramUserID] = d.LastMessageAt
	}
	if !last[10].Equal(clientTestAt(400)) {
		t.Fatalf("computed LastMessageAt = %v, want recomputed %v", last[10], clientTestAt(400))
	}
	if !last[20].Equal(clientTestAt(5)) {
		t.Fatalf("given LastMessageAt = %v, want kept %v", last[20], clientTestAt(5))
	}

	t.Run("open reader keeps snapshot", func(t *testing.T) {
		err := c.WithAccount(t.Context(), 1, 1, func(ctx context.Context, r usecase.TelegramAccountReader) error {
			if err := c.AppendMessages(1, 1, 10, []domain.Message{clientTestMsg(12, 500, domain.MessageDirectionOut)}); err != nil {
				return err
			}
			if _, err := r.ListDialogs(ctx); err != nil {
				return err
			}
			got, err := r.ListHistory(ctx, usecase.TelegramDialog{TelegramUserID: 10}, 11)
			if err != nil {
				return err
			}
			if len(got) != 0 {
				t.Fatalf("reader saw messages appended after WithAccount entry: %v", clientTestIDs(got))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("WithAccount: %v", err)
		}
	})
}

func TestClientAppendMessagesValidation(t *testing.T) {
	in := domain.MessageDirectionIn
	tests := []struct {
		name      string
		companyID int64
		accountID int64
		userID    int64
		messages  []domain.Message
	}{
		{name: "zero company", companyID: 0, accountID: 1, userID: 10, messages: []domain.Message{clientTestMsg(4, 40, in)}},
		{name: "zero account", companyID: 1, accountID: 0, userID: 10, messages: []domain.Message{clientTestMsg(4, 40, in)}},
		{name: "zero telegram user", companyID: 1, accountID: 1, userID: 0, messages: []domain.Message{clientTestMsg(4, 40, in)}},
		{name: "first id equals last", companyID: 1, accountID: 1, userID: 10, messages: []domain.Message{clientTestMsg(3, 40, in)}},
		{name: "first id below last", companyID: 1, accountID: 1, userID: 10, messages: []domain.Message{clientTestMsg(2, 40, in)}},
		{name: "sent_at not after last", companyID: 1, accountID: 1, userID: 10, messages: []domain.Message{clientTestMsg(4, 30, in)}},
		{name: "id above int32", companyID: 1, accountID: 1, userID: 10, messages: []domain.Message{clientTestMsg(math.MaxInt32+1, 40, in)}},
		{name: "non-increasing new ids", companyID: 1, accountID: 1, userID: 10, messages: []domain.Message{clientTestMsg(5, 40, in), clientTestMsg(5, 50, in)}},
		{name: "non-increasing new sent_at", companyID: 1, accountID: 1, userID: 10, messages: []domain.Message{clientTestMsg(4, 50, in), clientTestMsg(5, 40, in)}},
		{name: "zero sent_at", companyID: 1, accountID: 1, userID: 10, messages: []domain.Message{{TelegramMessageID: 4, Direction: in}}},
		{name: "bad direction", companyID: 1, accountID: 1, userID: 10, messages: []domain.Message{clientTestMsg(4, 40, "sideways")}},
		{name: "valid then invalid", companyID: 1, accountID: 1, userID: 10, messages: []domain.Message{clientTestMsg(4, 40, in), clientTestMsg(5, 50, "")}},
		{name: "empty dialog zero id", companyID: 1, accountID: 1, userID: 20, messages: []domain.Message{clientTestMsg(0, 40, in)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := clientTestNew(t)
			before := clientTestSnapshot(t, c, 1, 1)
			err := c.AppendMessages(tt.companyID, tt.accountID, tt.userID, tt.messages)
			if !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("err = %v, want ErrValidation", err)
			}
			if after := clientTestSnapshot(t, c, 1, 1); !reflect.DeepEqual(after, before) {
				t.Fatalf("account data changed:\nbefore %+v\nafter  %+v", before, after)
			}
		})
	}
}

func TestClientAppendMessagesNotFound(t *testing.T) {
	msgs := []domain.Message{clientTestMsg(4, 40, domain.MessageDirectionIn)}
	tests := []struct {
		name      string
		companyID int64
		accountID int64
		userID    int64
	}{
		{name: "unknown account", companyID: 1, accountID: 2, userID: 10},
		{name: "same account in other company", companyID: 2, accountID: 1, userID: 10},
		{name: "unknown dialog", companyID: 1, accountID: 1, userID: 11},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := clientTestNew(t)
			before := clientTestSnapshot(t, c, 1, 1)
			err := c.AppendMessages(tt.companyID, tt.accountID, tt.userID, msgs)
			if !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("err = %v, want ErrNotFound", err)
			}
			if after := clientTestSnapshot(t, c, 1, 1); !reflect.DeepEqual(after, before) {
				t.Fatalf("account data changed:\nbefore %+v\nafter  %+v", before, after)
			}
		})
	}
}

func TestClientWithAccountErrors(t *testing.T) {
	c := clientTestNew(t)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, cancelExpired := context.WithDeadline(t.Context(), clientTestBase)
	defer cancelExpired()
	fnErr := errors.New("callback failed")

	tests := []struct {
		name      string
		ctx       context.Context
		companyID int64
		accountID int64
		nilFn     bool
		fnResult  error
		wantErr   error
		wantSame  bool
		wantCall  bool
	}{
		{name: "nil fn", companyID: 1, accountID: 1, nilFn: true, wantErr: domain.ErrValidation},
		{name: "zero company", companyID: 0, accountID: 1, wantErr: domain.ErrValidation},
		{name: "negative account", companyID: 1, accountID: -1, wantErr: domain.ErrValidation},
		{name: "canceled context", ctx: canceled, companyID: 1, accountID: 1, wantErr: context.Canceled},
		{name: "expired deadline", ctx: expired, companyID: 1, accountID: 1, wantErr: context.DeadlineExceeded},
		{name: "unregistered account", companyID: 1, accountID: 2, wantErr: usecase.ErrTelegramSessionInvalid},
		{name: "foreign company", companyID: 2, accountID: 1, wantErr: usecase.ErrTelegramSessionInvalid},
		{name: "fn error returned unchanged", companyID: 1, accountID: 1, fnResult: fnErr, wantErr: fnErr, wantSame: true, wantCall: true},
		{name: "success", companyID: 1, accountID: 1, wantCall: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			if tt.ctx != nil {
				ctx = tt.ctx
			}
			called := false
			var fn func(context.Context, usecase.TelegramAccountReader) error
			if !tt.nilFn {
				fn = func(context.Context, usecase.TelegramAccountReader) error {
					called = true
					return tt.fnResult
				}
			}
			err := c.WithAccount(ctx, tt.companyID, tt.accountID, fn)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantSame && err != tt.wantErr {
				t.Fatalf("err = %#v, want identical %#v", err, tt.wantErr)
			}
			if called != tt.wantCall {
				t.Fatalf("fn called = %v, want %v", called, tt.wantCall)
			}
		})
	}
}

func TestClientReaderAfterReturn(t *testing.T) {
	c := clientTestNew(t)
	var reader usecase.TelegramAccountReader
	var dialogs []usecase.TelegramDialog
	err := c.WithAccount(t.Context(), 1, 1, func(ctx context.Context, r usecase.TelegramAccountReader) error {
		reader = r
		var err error
		dialogs, err = r.ListDialogs(ctx)
		return err
	})
	if err != nil {
		t.Fatalf("WithAccount: %v", err)
	}

	tests := []struct {
		name string
		call func() (any, error)
	}{
		{name: "ListDialogs", call: func() (any, error) { return reader.ListDialogs(t.Context()) }},
		{name: "ListHistory", call: func() (any, error) { return reader.ListHistory(t.Context(), dialogs[0], 0) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.call()
			if err == nil {
				t.Fatalf("got %v, want error after WithAccount returned", got)
			}
			if !errors.Is(err, readerErrClosed) {
				t.Fatalf("err = %v, want readerErrClosed", err)
			}
		})
	}
}

// clientSyncKey identifies one dialog of one account in clientSyncRepoStub.
type clientSyncKey struct {
	companyID, accountID, telegramUserID int64
}

// clientSyncRepoStub is an in-memory usecase.SyncRepository: the checkpoint of
// a dialog is the largest imported TelegramMessageID.
type clientSyncRepoStub struct {
	stored  map[clientSyncKey][]domain.Message
	chatIDs map[clientSyncKey]int64
	calls   map[int64][]int64 // telegramUserID -> IDs passed to the last ImportDialog call
}

var _ usecase.SyncRepository = (*clientSyncRepoStub)(nil)

func newClientSyncRepoStub() *clientSyncRepoStub {
	return &clientSyncRepoStub{
		stored:  map[clientSyncKey][]domain.Message{},
		chatIDs: map[clientSyncKey]int64{},
		calls:   map[int64][]int64{},
	}
}

func (s *clientSyncRepoStub) ListSyncAccounts(context.Context) ([]usecase.SyncAccountRef, error) {
	return []usecase.SyncAccountRef{}, nil
}

func (s *clientSyncRepoStub) SyncAccountStatus(context.Context, int64, int64) (domain.AccountStatus, error) {
	return domain.StatusActive, nil
}

func (s *clientSyncRepoStub) DialogCheckpoint(_ context.Context, companyID, accountID, telegramUserID int64) (int64, error) {
	stored := s.stored[clientSyncKey{companyID, accountID, telegramUserID}]
	if len(stored) == 0 {
		return 0, nil
	}
	return stored[len(stored)-1].TelegramMessageID, nil
}

func (s *clientSyncRepoStub) ImportDialog(ctx context.Context, companyID, accountID int64, dialog usecase.TelegramDialog, messages []domain.Message) (usecase.SyncDialogResult, error) {
	key := clientSyncKey{companyID, accountID, dialog.TelegramUserID}
	checkpoint, _ := s.DialogCheckpoint(ctx, companyID, accountID, dialog.TelegramUserID)
	for _, m := range messages {
		if m.TelegramMessageID <= checkpoint {
			return usecase.SyncDialogResult{}, fmt.Errorf("%w: duplicate message %d", domain.ErrConflict, m.TelegramMessageID)
		}
		checkpoint = m.TelegramMessageID
	}
	chatID, ok := s.chatIDs[key]
	if !ok {
		chatID = int64(len(s.chatIDs) + 1)
		s.chatIDs[key] = chatID
	}
	s.stored[key] = append(s.stored[key], messages...)
	s.calls[dialog.TelegramUserID] = clientTestIDs(messages)
	return usecase.SyncDialogResult{ChatID: chatID, NewMessages: len(messages)}, nil
}

func TestClientSyncUsecaseIncremental(t *testing.T) {
	in, out := domain.MessageDirectionIn, domain.MessageDirectionOut
	dialogs := []Dialog{
		{Meta: usecase.TelegramDialog{TelegramUserID: 10, Name: "Alice"}, Messages: []domain.Message{
			clientTestMsg(1, 10, in), clientTestMsg(2, 20, out), clientTestMsg(5, 30, in),
		}},
		{Meta: usecase.TelegramDialog{TelegramUserID: 20, Name: "Bob"}, Messages: []domain.Message{
			clientTestMsg(7, 15, out), clientTestMsg(8, 25, in),
		}},
		{Meta: usecase.TelegramDialog{TelegramUserID: 30, Name: "Empty", LastMessageAt: clientTestAt(1)}},
	}
	client := NewClient()
	if err := client.SetAccount(1, 1, dialogs); err != nil {
		t.Fatalf("SetAccount: %v", err)
	}
	repo := newClientSyncRepoStub()
	syncUC := usecase.NewSyncUsecase(repo, client, usecase.SyncOptions{})
	ctx := t.Context() // no auth claims: owner access

	run := func(step string, wantChats, wantNew int, wantCalls map[int64][]int64) {
		t.Helper()
		repo.calls = map[int64][]int64{}
		got, err := syncUC.SyncAccount(ctx, 1, 1)
		if err != nil {
			t.Fatalf("%s: SyncAccount: %v", step, err)
		}
		if got.ChatsProcessed != wantChats || got.NewMessages != wantNew {
			t.Fatalf("%s: result = %+v, want ChatsProcessed=%d NewMessages=%d", step, got, wantChats, wantNew)
		}
		if !reflect.DeepEqual(repo.calls, wantCalls) {
			t.Fatalf("%s: imported IDs = %v, want %v", step, repo.calls, wantCalls)
		}
	}
	stored := func(userID int64) []domain.Message {
		return repo.stored[clientSyncKey{1, 1, userID}]
	}

	run("first sync", 2, 5, map[int64][]int64{10: {1, 2, 5}, 20: {7, 8}})
	for _, d := range dialogs[:2] {
		if got := stored(d.Meta.TelegramUserID); !reflect.DeepEqual(got, d.Messages) {
			t.Fatalf("stored for %d = %+v, want %+v", d.Meta.TelegramUserID, got, d.Messages)
		}
	}
	if _, ok := repo.stored[clientSyncKey{1, 1, 30}]; ok {
		t.Fatal("empty dialog must be skipped, not imported")
	}

	run("repeated sync", 2, 0, map[int64][]int64{10: {}, 20: {}})
	if len(stored(10)) != 3 || len(stored(20)) != 2 {
		t.Fatalf("repeated sync changed stored data: %v / %v", clientTestIDs(stored(10)), clientTestIDs(stored(20)))
	}

	added := []domain.Message{clientTestMsg(9, 40, out), clientTestMsg(12, 50, in)}
	if err := client.AppendMessages(1, 1, 20, added); err != nil {
		t.Fatalf("AppendMessages: %v", err)
	}
	run("sync after append", 2, 2, map[int64][]int64{10: {}, 20: {9, 12}})
	if got := stored(20)[2:]; !reflect.DeepEqual(got, added) {
		t.Fatalf("appended stored = %+v, want %+v", got, added)
	}

	t.Run("unregistered account", func(t *testing.T) {
		repo.calls = map[int64][]int64{}
		_, err := syncUC.SyncAccount(ctx, 1, 2)
		if !errors.Is(err, usecase.ErrTelegramSessionInvalid) {
			t.Fatalf("err = %v, want ErrTelegramSessionInvalid", err)
		}
		if len(repo.calls) != 0 {
			t.Fatalf("ImportDialog called for unregistered account: %v", repo.calls)
		}
	})
}
