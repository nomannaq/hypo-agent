package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	inertia "github.com/romsar/gonertia/v2"

	"nomanqureshi.dev/hpyo-agent/internal/runtime"
)

func TestWorkspacePagesOnlyShareOwnedChats(t *testing.T) {
	s := childEventsTestServer(t)
	s.scheduler = runtime.Scheduler{DB: s.db}
	ctx := t.Context()
	if _, err := s.db.Exec(ctx, `INSERT INTO users (id, name, email, password_hash) VALUES (2, 'Two', 'two@test', '-');
		INSERT INTO conversations (id, user_id, title) VALUES ('other', 2, 'Private chat')`); err != nil {
		t.Fatal(err)
	}
	for _, component := range []string{"settings/profile", "schedules"} {
		t.Run(component, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/"+component, nil)
			r.Header.Set("X-Inertia", "true")
			r = r.WithContext(context.WithValue(r.Context(), userKey{}, &user{ID: 1}))
			w := httptest.NewRecorder()
			if component == "schedules" {
				s.schedulesPage(w, r)
			} else {
				s.render(w, r, component)
			}
			var result struct {
				Props struct {
					Conversations []conversationLink
					Schedules     json.RawMessage
				}
			}
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if component == "schedules" && len(result.Props.Schedules) == 0 {
				t.Fatal("schedules page props were dropped")
			}
			chats := result.Props.Conversations
			if len(chats) != 1 || chats[0].ID != "chat" {
				t.Fatalf("expected only the signed-in owner's chat, got %+v", chats)
			}
		})
	}
}

func TestRenderMergesPageAndSharedProps(t *testing.T) {
	app, err := inertia.New("<html></html>")
	if err != nil {
		t.Fatal(err)
	}
	s := &server{app: &inertia.ViteInstance{Inertia: app}}
	r := httptest.NewRequest("GET", "/agent", nil)
	r.Header.Set("X-Inertia", "true")
	ctx := inertia.SetProp(r.Context(), "auth", map[string]any{"user": &user{ID: 1}})
	w := httptest.NewRecorder()
	s.render(w, r.WithContext(ctx), "agent", inertia.Props{"conversationID": "chat-1"})
	var result struct {
		Props struct {
			ConversationID string
			Auth           struct {
				User *user
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Props.ConversationID != "chat-1" || result.Props.Auth.User == nil || result.Props.Auth.User.ID != 1 {
		t.Fatalf("missing page or shared props: %s", w.Body.String())
	}
}
