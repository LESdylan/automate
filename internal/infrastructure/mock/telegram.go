package mock

import (
	"cmp"

	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type update struct {
	id       int64
	data     object
	received time.Time
}

func (s *server) enqueue(w http.ResponseWriter, r *http.Request) {
	var data object
	if !read(r.Context(), r, &data) {
		w.WriteHeader(400)
		return
	}
	id, err := strconv.ParseInt(fmt.Sprint(data["update_id"]), 10, 64)
	if err != nil || id < 0 {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i, found := slices.BinarySearchFunc(s.updates, id, func(u update, n int64) int { return cmp.Compare(u.id, n) })
	if found {
		w.WriteHeader(409)
		return
	}
	data["update_id"] = id
	s.updates = slices.Insert(s.updates, i, update{id, data, time.Now()})
	reply(r.Context(), w, true)
}

func (s *server) telegram(w http.ResponseWriter, r *http.Request) {
	bot := r.PathValue("bot")
	if !strings.HasPrefix(bot, "bot") || len(bot) == 3 {
		w.WriteHeader(404)
		return
	}
	data := object{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(400)
			return
		}
		for k := range r.PostForm {
			data[k] = r.PostForm.Get(k)
		}
	} else if r.ContentLength != 0 && (!read(r.Context(), r, &data) || data == nil) {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	method := r.PathValue("method")
	switch method {
	case "getUpdates", "sendMessage", "answerCallbackQuery", "setWebhook", "deleteWebhook", "getWebhookInfo":
		s.calls[method]++
	}
	switch method {
	case "getUpdates":
		offset, limit := int64(0), 100
		var err error
		if v, ok := data["offset"]; ok {
			offset, err = strconv.ParseInt(fmt.Sprint(v), 10, 64)
		}
		if v, ok := data["limit"]; ok && err == nil {
			limit, err = strconv.Atoi(fmt.Sprint(v))
		}
		if err != nil || limit < 1 || limit > 100 {
			w.WriteHeader(400)
			return
		}
		s.updates = slices.DeleteFunc(s.updates, func(u update) bool { return time.Since(u.received) >= 24*time.Hour || u.id < offset })
		if offset < 0 {
			start := max(0, int64(len(s.updates))+offset)
			s.updates = slices.Delete(s.updates, 0, int(start))
		}
		batch := make([]object, min(limit, len(s.updates)))
		for i := range batch {
			batch[i] = s.updates[i].data
		}
		result = batch
	case "sendMessage", "answerCallbackQuery":
		if method == "sendMessage" {
			if data["chat_id"] == nil || data["text"] == nil {
				w.WriteHeader(400)
				return
			}
			chat := data["chat_id"]
			if v, err := strconv.ParseInt(fmt.Sprint(chat), 10, 64); err == nil {
				chat = v
			}
			result = object{"message_id": len(s.sent) + 1, "chat": object{"id": chat, "type": "private"}, "date": time.Now().Unix(), "text": data["text"]}
		} else {
			if data["callback_query_id"] == nil {
				w.WriteHeader(400)
				return
			}
			result = true
		}
		data["method"] = method
		s.sent = append(s.sent, data)
	case "setWebhook", "deleteWebhook":
		target, _ := data["url"].(string)
		if method == "setWebhook" && target == "" {
			w.WriteHeader(400)
			return
		}
		s.webhook = target
		result = true
		data["method"] = method
		s.sent = append(s.sent, data)
	case "getWebhookInfo":
		result = object{"url": s.webhook, "pending_update_count": 0}
	default:
		w.WriteHeader(404)
		return
	}
	reply(r.Context(), w, object{"ok": true, "result": result})
}
