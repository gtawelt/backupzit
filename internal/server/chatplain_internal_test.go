package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestChatChannelValidate(t *testing.T) {
	ok := []ChatChannel{
		{Name: "a", Kind: "discord", URL: "https://discord.com/api/webhooks/1/x"},
		{Name: "a", Kind: "telegram", URL: "https://api.telegram.org/bot1:x/sendMessage?chat_id=-100", Secret: "dropped"},
		{Name: "a", Kind: "ntfy", URL: "http://ntfy.lan/backups", Secret: "tk_x"},
		{Name: "a", Kind: "ntfy", URL: "https://ntfy.sh/backups/"},
	}
	for _, c := range ok {
		c := c
		if err := c.Validate(); err != nil {
			t.Errorf("%s %s: %v", c.Kind, c.URL, err)
		}
		if c.Kind == "telegram" && c.Secret != "" {
			t.Error("telegram keeps a secret")
		}
		if c.Kind == "ntfy" && c.Name == "a" && strings.HasSuffix(c.URL, "lan/backups") && c.Secret != "tk_x" {
			t.Error("ntfy lost its token")
		}
	}
	bad := []ChatChannel{
		{Name: "a", Kind: "discord", URL: "http://discord.com/api/webhooks/1/x"},
		{Name: "a", Kind: "telegram", URL: "https://api.telegram.org/bot1:x/sendMessage"},
		{Name: "a", Kind: "ntfy", URL: "https://ntfy.sh/"},
		{Name: "a", Kind: "ntfy", URL: "https://ntfy.sh/a/b"},
		{Name: "a", Kind: "sms", URL: "https://x.example/"},
	}
	for _, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("%s %s accepted", c.Kind, c.URL)
		}
	}
}

func TestPlainPayload(t *testing.T) {
	long := strings.Repeat("ä", 3000)
	body, target := plainPayload(ChatChannel{Kind: "discord", URL: "https://d.example/hook"}, "T", long, "https://c/runs/1", "Open", true)
	var d struct{ Content string }
	json.Unmarshal(body, &d)
	if target != "https://d.example/hook" || len([]rune(d.Content)) > 2000 || !strings.HasSuffix(d.Content, "…") {
		t.Errorf("discord not clipped to 2000 characters: %d", len([]rune(d.Content)))
	}
	body, target = plainPayload(ChatChannel{Kind: "ntfy", URL: "https://ntfy.example:8443/my-topic?x=1"}, "Titel ü", "", "", "Open", false)
	var n map[string]any
	json.Unmarshal(body, &n)
	if target != "https://ntfy.example:8443/" || n["topic"] != "my-topic" || n["priority"] != 3.0 || n["message"] != "Titel ü" || n["click"] != nil {
		t.Errorf("ntfy: %s %v", target, n)
	}
}
