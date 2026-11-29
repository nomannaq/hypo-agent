package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManageConversation(t *testing.T) {
	s := childEventsTestServer(t)
	ctx := t.Context()
	if _, err := s.db.Exec(ctx, "INSERT INTO users (id, name, email, password_hash) VALUES (2, 'Two', 'two@test', '-')"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("PATCH /api/conversations/{id}", s.authOnly(s.renameConversation))
	mux.HandleFunc("DELETE /api/conversations/{id}", s.authOnly(s.deleteConversation))

	request := func(method string, owner int64, body string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/conversations/chat", strings.NewReader(body))
		r = r.WithContext(context.WithValue(r.Context(), userKey{}, &user{ID: owner}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s as %d: got %d, want %d: %s", method, owner, w.Code, want, w.Body.String())
		}
	}

	request(http.MethodPatch, 2, `{"title":"Other user's rename"}`, http.StatusNotFound)
	request(http.MethodDelete, 2, "", http.StatusNotFound)
	request(http.MethodPatch, 1, `{"title":" "}`, http.StatusBadRequest)
	request(http.MethodPatch, 1, `{"title":" Revised name "}`, http.StatusNoContent)
	chats, err := s.conversationLinks(ctx, 1)
	if err != nil || len(chats) != 1 || chats[0].Title != "Revised name" {
		t.Fatalf("updated conversation: %+v, %v", chats, err)
	}
	request(http.MethodDelete, 1, "", http.StatusConflict)

	if _, err := s.db.Exec(ctx, `UPDATE agent_runs SET status = 'succeeded' WHERE id = 'root';
		INSERT INTO schedules (id, user_id, conversation_id, source_key, prompt, fire_at, starts_at, timezone, next_check, status, workflow_input)
		VALUES ('scheduled', 1, 'chat', 'source', 'Check again', now(), now(), 'UTC', now(), 'pending', '{}');
		INSERT INTO memories (id, user_id, source_run, source_key, kind, content)
		VALUES ('remembered', 1, 'root', 'note', 'note', 'A saved note')`); err != nil {
		t.Fatal(err)
	}
	request(http.MethodDelete, 1, "", http.StatusNoContent)
	var remaining int
	if err := s.db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM conversations WHERE id = 'chat') +
		(SELECT count(*) FROM agent_runs WHERE id = 'root') +
		(SELECT count(*) FROM schedules WHERE id = 'scheduled') +
		(SELECT count(*) FROM memories WHERE id = 'remembered')`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("deleted conversation left %d rows: %v", remaining, err)
	}
}
