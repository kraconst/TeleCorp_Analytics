package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

type morphologyStub struct {
	Recognizer
	apply func([]inflection) ([]string, error)
}

func (m morphologyStub) Inflect(_ context.Context, items []inflection) ([]string, error) {
	return m.apply(items)
}

func TestRestoreFieldsPerOccurrence(t *testing.T) {
	p, err := newPseudonymiser()
	if err != nil {
		t.Fatal(err)
	}
	p.kinds = map[string]string{"Иван Петров": "PERSON", "Москве": "LOCATION", "Вектор": "ORG", "123": "CONTRACT"}
	person, place, org, contract := p.token("Иван Петров"), p.token("Москве"), p.token("Вектор"), p.token("123")
	fields := []string{
		person + " из " + org + " по договору " + contract + ". Отправьте " + person,
		"Город: " + place + "; с " + person,
		"Ошибка: " + person,
		"Город: " + place,
	}
	cases := [][]string{{"NOM", "DAT"}, {"NOM", "INS"}, {"BAD"}, {"NOM"}}
	wantItems := []inflection{
		{"Иван Петров", "PERSON", "NOM"}, {"Иван Петров", "PERSON", "DAT"},
		{"Москве", "LOCATION", "NOM"}, {"Иван Петров", "PERSON", "INS"},
		{"Москве", "LOCATION", "NOM"},
	}
	calls := 0
	stub := morphologyStub{apply: func(items []inflection) ([]string, error) {
		calls++
		if !slices.Equal(items, wantItems) {
			t.Fatalf("wrong local payload: %+v", items)
		}
		return []string{"Иван Петров", "Ивану Петрову", "Москва", "Иваном Петровым", "Москва"}, nil
	}}
	got := p.restoreFields(t.Context(), stub, fields, cases)
	want := []string{"Иван Петров из Вектор по договору 123. Отправьте Ивану Петрову", "Город: Москва; с Иваном Петровым", "Ошибка: Иван Петров", "Город: Москва"}
	if calls != 1 || !slices.Equal(got, want) || p.restore(place) != "Москве" {
		t.Fatalf("unexpected inflection: %d calls, %v", calls, got)
	}
}

func TestRestoreFieldsSkippedOccurrences(t *testing.T) {
	p, err := newPseudonymiser()
	if err != nil {
		t.Fatal(err)
	}
	p.kinds = map[string]string{"Ирина": "PERSON", "Туле": "LOCATION"}
	person, place := p.token("Ирина"), p.token("Туле")
	stub := morphologyStub{apply: func(items []inflection) ([]string, error) {
		if !slices.Equal(items, []inflection{{"Туле", "LOCATION", "NOM"}, {"Ирина", "PERSON", "DAT"}}) {
			t.Fatalf("unexpected items: %+v", items)
		}
		return []string{"Тула", "Ирине"}, nil
	}}
	fields := []string{person + " [PERSON_ABCDEFGHIJKL_99] " + place + " " + person, place + " " + person}
	got := p.restoreFields(t.Context(), stub, fields, [][]string{{"", "", "NOM", ""}, {"", "DAT"}})
	if !slices.Equal(got, []string{"Ирина [скрыто] Тула Ирина", "Туле Ирине"}) {
		t.Fatal(got)
	}
}

func TestRestoreFieldsForeignMarkerKeepsSiblingAligned(t *testing.T) {
	p, err := newPseudonymiser()
	if err != nil {
		t.Fatal(err)
	}
	p.kinds = map[string]string{"Туле": "LOCATION"}
	place := p.token("Туле")
	stub := morphologyStub{apply: func(items []inflection) ([]string, error) {
		if !slices.Equal(items, []inflection{{"Туле", "LOCATION", "NOM"}}) {
			t.Fatalf("unexpected items: %+v", items)
		}
		return []string{"Тула"}, nil
	}}
	for _, foreign := range []string{"[PERSON_ABCDEFGHIJKL_99]", "[" + place + "]", strings.Trim(place, "[]")} {
		field := foreign + " " + place
		codes := parseCases(field, json.RawMessage(`{"LOCATION":["NOM"]}`))
		got := p.restoreFields(t.Context(), stub, []string{field}, [][]string{codes})
		if got[0] != "[скрыто] Тула" {
			t.Errorf("%v: %v", codes, got)
		}
	}
}

func TestRestoreFieldsExplicitRecipient(t *testing.T) {
	p, err := newPseudonymiser()
	if err != nil {
		t.Fatal(err)
	}
	p.kinds = map[string]string{"Иван": "PERSON", "ZX-1": "CONTRACT"}
	person, contract := p.token("Иван"), p.token("ZX-1")
	stub := morphologyStub{apply: func(items []inflection) ([]string, error) {
		want := []string{"DAT", "DAT", "DAT", "DAT", "ACC", "ACC", "DAT"}
		if len(items) != len(want) {
			t.Fatal(items)
		}
		for i, item := range items {
			if item.Case != want[i] {
				t.Errorf("item %d: %v", i, item)
			}
		}
		return []string{"Ивану", "Ивану", "Ивану", "Ивану", "Ивана", "Ивана", "Ивану"}, nil
	}}
	fields := []string{"Доставить договор № " + contract + " лично " + person, "Доставка договора № " + contract + " лично " + person, "передать документы лично " + person, "Доставить посылку лично " + person, "доставить лично " + person + " в аэропорт", "лично " + person, "передать документы лично " + person, "Договор № " + contract + " нужно доставить лично " + person + " в Казань"}
	got := p.restoreFields(t.Context(), stub, fields, [][]string{{"ACC"}, {"ACC"}, {"ACC"}, {"ACC"}, {"ACC"}, {"ACC"}, nil, {"ACC"}})
	if got[0] != "Доставить договор № ZX-1 лично Ивану" || got[4] != "доставить лично Ивана в аэропорт" || got[6] != "передать документы лично Иван" {
		t.Fatal(got)
	}
}

func TestRestoreFieldsAboutPreposition(t *testing.T) {
	p, err := newPseudonymiser()
	if err != nil {
		t.Fatal(err)
	}
	p.kinds = map[string]string{"Анна Котова": "PERSON", "Павел": "PERSON", "Омск": "LOCATION", "Омске": "LOCATION", "Ялта": "LOCATION"}
	anna, pavel := p.token("Анна Котова"), p.token("Павел")
	omsk, yalta := p.token("Омск"), p.token("Ялта")
	fields := []string{
		"Речь идёт о " + anna + ", об " + pavel + " и о " + omsk + ".",
		"О  " + anna + ". Об " + yalta + ".",
		"Это " + anna + ", слово " + omsk + ", о " + anna + ", о " + anna,
		"Речь о " + p.token("Омске") + ".",
	}
	codes := [][]string{{"PRE", "PRE", "PRE"}, {"PRE", "PRE"}, {"PRE", "PRE", "DAT", ""}, {"PRE"}}
	stub := morphologyStub{apply: func(items []inflection) ([]string, error) {
		return []string{"Анне Котовой", "Павле", "Омске", "Анне Котовой", "Ялте", "Анне Котовой", "Омске", "Анне Котовой", "Омске"}, nil
	}}
	want := []string{
		"Речь идёт об Анне Котовой, о Павле и об Омске.",
		"Об  Анне Котовой. О Ялте.",
		"Это Анне Котовой, слово Омске, о Анне Котовой, о Анна Котова",
		"Речь об Омске.",
	}
	if got := p.restoreFields(t.Context(), stub, fields, codes); !slices.Equal(got, want) {
		t.Fatalf("unexpected prepositions: %v", got)
	}
	stub.apply = func(items []inflection) ([]string, error) { return nil, errors.New("offline") }
	if got := p.restoreFields(t.Context(), stub, fields, codes); got[0] != "Речь идёт о Анна Котова, об Павел и о Омск." {
		t.Fatalf("changed prepositions without inflection: %v", got)
	}
}

func TestRestoreFieldsSafeFallback(t *testing.T) {
	p, err := newPseudonymiser()
	if err != nil {
		t.Fatal(err)
	}
	p.kinds = map[string]string{"Туле": "LOCATION", "Ирина": "PERSON"}
	place, omitted := p.token("Туле"), p.token("Ирина")
	p.onlySent(place)
	fields := []string{place + " " + omitted + " " + strings.Trim(place, "[]")}
	want := []string{"Туле [скрыто] [скрыто]"}
	never := morphologyStub{apply: func([]inflection) ([]string, error) {
		t.Fatal("unexpected local request")
		return nil, nil
	}}
	for _, codes := range [][][]string{nil, {{}}, {{"", ""}}, {{"DAT", "NOM", "NOM"}}, {{"XXX", ""}}, {{"NOM"}, nil}} {
		if got := p.restoreFields(t.Context(), never, fields, codes); !slices.Equal(got, want) {
			t.Errorf("%v: %v", codes, got)
		}
	}
	for _, forms := range [][]string{nil, {}, {"Москва", "Тула"}, {"[PERSON_ABCD_1]"}, {"<script>"}, {"Тула\n"}} {
		stub := morphologyStub{apply: func(items []inflection) ([]string, error) {
			if len(items) != 1 || items[0].Text != "Туле" {
				t.Fatal("unexpected sensitive data")
			}
			if forms == nil {
				return nil, errors.New("offline")
			}
			return forms, nil
		}}
		if got := p.restoreFields(t.Context(), stub, fields, [][]string{{"NOM", ""}}); !slices.Equal(got, want) {
			t.Errorf("unsafe fallback: %v", got)
		}
	}
}

func TestSlovnetInflect(t *testing.T) {
	items := []inflection{{"Казань", "LOCATION", "PRE"}}
	for _, tc := range []struct {
		status int
		body   string
		ok     bool
	}{
		{200, `{"forms":["Казани"]}`, true},
		{200, `{"forms":["Казани"],"other":true}`, false},
		{200, `{"forms":["Казани"]}{}`, false},
		{200, `{"forms":[null]}`, false},
		{200, `{"forms":[]}`, false},
		{200, strings.Repeat(" ", 256<<10) + `{"forms":["Казани"]}`, false},
		{503, "Казань", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Items []inflection `json:"items"`
			}
			if r.URL.Path != "/inflect" || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || !slices.Equal(body.Items, items) {
				t.Error("wrong request")
			}
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		s, err := NewSlovnet(srv.URL, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.Inflect(t.Context(), items)
		srv.Close()
		if tc.ok {
			if err != nil || !slices.Equal(got, []string{"Казани"}) {
				t.Fatalf("forms %v err %v", got, err)
			}
		} else if !errors.Is(err, errInflection) || got != nil {
			t.Fatalf("invalid result: %v %v", got, err)
		}
	}
}

func TestSlovnetInflectLimits(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request") }))
	defer srv.Close()
	s, err := NewSlovnet(srv.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, items := range [][]inflection{nil, make([]inflection, 129), {{"Москва", "ORG", "NOM"}}, {{"Москва", "LOCATION", "INVALID"}}, {{strings.Repeat("а", 257), "LOCATION", "NOM"}}} {
		if _, err := s.Inflect(t.Context(), items); err == nil {
			t.Error("invalid payload accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Inflect(ctx, []inflection{{"Тула", "LOCATION", "GEN"}}); err == nil {
		t.Fatal("cancellation ignored")
	}
}
