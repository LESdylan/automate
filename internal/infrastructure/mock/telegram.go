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
	data, ok := parseTelegramBody(r)
	if !ok {
		w.WriteHeader(400)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	result, status := s.dispatchTelegram(r.PathValue("method"), data)
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	reply(r.Context(), w, object{"ok": true, "result": result})
}

func parseTelegramBody(r *http.Request) (object, bool) {
	data := object{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err != nil {
			return nil, false
		}
		for k := range r.PostForm {
			data[k] = r.PostForm.Get(k)
		}
		return data, true
	}
	if r.ContentLength != 0 && (!read(r.Context(), r, &data) || data == nil) {
		return nil, false
	}
	return data, true
}

func (s *server) dispatchTelegram(method string, data object) (any, int) {
	switch method {
	case "getUpdates":
		s.calls[method]++
		return s.telegramGetUpdates(data)
	case "sendMessage":
		s.calls[method]++
		return s.telegramSendMessage(data)
	case "answerCallbackQuery":
		s.calls[method]++
		return s.telegramAnswerCallback(data)
	case "setWebhook", "deleteWebhook":
		s.calls[method]++
		return s.telegramWebhook(method, data)
	case "getWebhookInfo":
		s.calls[method]++
		return object{"url": s.webhook, "pending_update_count": 0}, http.StatusOK
	default:
		return nil, http.StatusNotFound
	}
}

func (s *server) telegramGetUpdates(data object) (any, int) {
	offset, limit := int64(0), 100
	var err error
	if v, ok := data["offset"]; ok {
		offset, err = strconv.ParseInt(fmt.Sprint(v), 10, 64)
	}
	if v, ok := data["limit"]; ok && err == nil {
		limit, err = strconv.Atoi(fmt.Sprint(v))
	}
	if err != nil || limit < 1 || limit > 100 {
		return nil, http.StatusBadRequest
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
	return batch, http.StatusOK
}

func (s *server) telegramSendMessage(data object) (any, int) {
	if data["chat_id"] == nil || data["text"] == nil {
		return nil, http.StatusBadRequest
	}
	chat := data["chat_id"]
	if v, err := strconv.ParseInt(fmt.Sprint(chat), 10, 64); err == nil {
		chat = v
	}
	result := object{"message_id": len(s.sent) + 1, "chat": object{"id": chat, "type": "private"}, "date": time.Now().Unix(), "text": data["text"]}
	if preview, ok := data["link_preview_options"]; ok {
		result["link_preview_options"] = preview
	}
	data["method"] = "sendMessage"
	s.sent = append(s.sent, data)
	return result, http.StatusOK
}

func (s *server) telegramAnswerCallback(data object) (any, int) {
	if data["callback_query_id"] == nil {
		return nil, http.StatusBadRequest
	}
	data["method"] = "answerCallbackQuery"
	s.sent = append(s.sent, data)
	return true, http.StatusOK
}

func (s *server) telegramWebhook(method string, data object) (any, int) {
	target, _ := data["url"].(string)
	if method == "setWebhook" && target == "" {
		return nil, http.StatusBadRequest
	}
	s.webhook = target
	data["method"] = method
	s.sent = append(s.sent, data)
	return true, http.StatusOK
}
