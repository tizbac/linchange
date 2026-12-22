package ai

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
)

func TestCanonicalProxyHostEntry(t *testing.T) {
	ok := []struct{ in, want string }{
		{"api.openai.com", "api.openai.com"},
		{"  API.Anthropic.com ", "api.anthropic.com"},
		{"api.openai.com.", "api.openai.com"},
		{"10.0.0.5", "10.0.0.5"},
		{"10.254.0.0/16", "10.254.0.0/16"},
		{"10.254.1.23/16", "10.254.0.0/16"},
		{"fd00::/8", "fd00::/8"},
	}
	for _, c := range ok {
		got, err := canonicalProxyHostEntry(c.in)
		if err != nil || got != c.want {
			t.Errorf("canonical(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}

	bad := []string{
		"", "   ", "two words here", "https://api.openai.com", "api.openai.com/v1",
		"api.openai.com:443", "user@api.openai.com", "-bad.example.com",
		"bad..example.com", strings.Repeat("a", 254) + ".com",
		// Addresses the proxy never reaches, even as allowlist entries.
		"127.0.0.1", "127.1.2.3", "169.254.169.254", "0.0.0.0", "224.0.0.1",
		"::1", "fe80::1", "ff02::1",
		"127.0.0.0/8", "169.254.0.0/16", "224.0.0.0/4", "::1/128", "fe80::/10",
		// Not addresses at all.
		"not a cidr/24", "10.1.2.3/33", "example.com/path",
	}
	for _, in := range bad {
		if _, err := canonicalProxyHostEntry(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("canonical(%q) accepted or wrong error: %v", in, err)
		}
	}
}

func TestValidateProviderBaseURL(t *testing.T) {
	for _, in := range []string{
		"", "https://api.openai.com/v1", "https://gateway.internal.example/v1",
		"http://10.0.0.5:8080/v1",
	} {
		if err := ValidateProviderBaseURL(in); err != nil {
			t.Errorf("ValidateProviderBaseURL(%q) = %v, want nil", in, err)
		}
	}
	for _, in := range []string{
		"api.openai.com/v1", "ftp://api.openai.com/v1",
		"https://user:pw@api.openai.com/v1", "https://api.openai.com/v1?x=1",
		"https://api.openai.com/v1#x", "http://127.0.0.1:9000/v1",
		"http://169.254.169.254/v1", "http://[::1]:9000/v1", "http://0.0.0.0/v1",
	} {
		if err := ValidateProviderBaseURL(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateProviderBaseURL(%q) = %v, want ErrInvalid", in, err)
		}
	}
}

func TestBlockedProxyIP(t *testing.T) {
	blocked := []string{"127.0.0.1", "127.5.5.5", "169.254.169.254", "0.0.0.0", "224.0.0.1", "::1", "fe80::1", "ff00::1"}
	for _, s := range blocked {
		if !blockedProxyIP(net.ParseIP(s)) {
			t.Errorf("%s should be blocked", s)
		}
	}
	allowed := []string{"10.0.0.1", "172.16.0.1", "192.168.1.1", "8.8.8.8", "fd00::1", "2606:4700::1"}
	for _, s := range allowed {
		if blockedProxyIP(net.ParseIP(s)) {
			t.Errorf("%s should not be blocked", s)
		}
	}
}

func TestProxyAllowlistMatching(t *testing.T) {
	allow := buildProxyAllowlist([]ProxyHostEntry{
		{Entry: "api.openai.com"},
		{Entry: "10.254.0.0/16"},
		{Entry: "192.0.2.7"},
	})
	if !allow.allowsHost("api.openai.com") || !allow.allowsHost("API.OPENAI.COM") {
		t.Error("exact hostname not matched")
	}
	if allow.allowsHost("api.evil.com") {
		t.Error("unknown hostname matched")
	}
	if !allow.allowsIP(net.ParseIP("10.254.5.9")) {
		t.Error("IP inside allowed CIDR not matched")
	}
	if allow.allowsIP(net.ParseIP("10.255.5.9")) {
		t.Error("IP outside allowed CIDR matched")
	}
	if !allow.allowsIP(net.ParseIP("192.0.2.7")) {
		t.Error("exact IP not matched")
	}
	if allow.allowsIP(net.ParseIP("192.0.2.8")) {
		t.Error("neighbor of exact IP matched")
	}
}

func completeBody() json.RawMessage {
	return json.RawMessage(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
}

func TestProxyTarget(t *testing.T) {
	allow := buildProxyAllowlist([]ProxyHostEntry{
		{Entry: "api.openai.com"},
		{Entry: "api.anthropic.com"},
		{Entry: "10.254.0.0/16"},
	})

	// The shape that must be refused, with the reason it carries.
	bad := []struct {
		name string
		set  ProxySettings
	}{
		{"unknown provider", ProxySettings{Provider: "gemini", BaseURL: "https://api.openai.com/v1", Body: completeBody()}},
		{"empty base", ProxySettings{Provider: ProviderOpenAI, Body: completeBody()}},
		{"not a url", ProxySettings{Provider: ProviderOpenAI, BaseURL: "api.openai.com/v1", Body: completeBody()}},
		{"bad scheme", ProxySettings{Provider: ProviderOpenAI, BaseURL: "ftp://api.openai.com/v1", Body: completeBody()}},
		{"credentials in url", ProxySettings{Provider: ProviderOpenAI, BaseURL: "https://user:pw@api.openai.com/v1", Body: completeBody()}},
		{"query in url", ProxySettings{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/v1?x=1", Body: completeBody()}},
		{"unlisted literal ip", ProxySettings{Provider: ProviderOpenAI, BaseURL: "http://198.51.100.1/v1", Body: completeBody()}},
		{"unreachable literal", ProxySettings{Provider: ProviderOpenAI, BaseURL: "http://127.0.0.1:9000/v1", Body: completeBody()}},
		{"no body", ProxySettings{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/v1"}},
		{"not json", ProxySettings{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/v1", Body: json.RawMessage(`[1,2]`)}},
		{"no model", ProxySettings{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/v1", Body: json.RawMessage(`{"messages":[{"role":"user","content":"x"}]}`)}},
		{"no messages", ProxySettings{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/v1", Body: json.RawMessage(`{"model":"m"}`)}},
		{"empty messages", ProxySettings{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/v1", Body: json.RawMessage(`{"model":"m","messages":[]}`)}},
		{"anthropic without max_tokens", ProxySettings{Provider: ProviderAnthropic, BaseURL: "https://api.anthropic.com/v1", APIKey: "k", Body: json.RawMessage(`{"model":"m","messages":[{"role":"user","content":"x"}]}`)}},
		{"anthropic without key", ProxySettings{Provider: ProviderAnthropic, BaseURL: "https://api.anthropic.com/v1", Body: json.RawMessage(`{"model":"m","messages":[{"role":"user","content":"x"}],"max_tokens":100}`)}},
	}
	for _, c := range bad {
		if _, err := ProxyTarget(c.set, allow); err == nil {
			t.Errorf("%s: accepted", c.name)
		}
	}

	// The shapes that must pass.
	good := []struct {
		set  ProxySettings
		want string
	}{
		{
			ProxySettings{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/v1", APIKey: "sk", Body: completeBody()},
			"https://api.openai.com/v1/chat/completions",
		},
		{
			// A private self-hosted endpoint, allowed by CIDR, keyless.
			ProxySettings{Provider: ProviderOpenAI, BaseURL: "http://10.254.251.168/v1", Body: completeBody()},
			"http://10.254.251.168/v1/chat/completions",
		},
		{
			// Dot segments clean onto the completion path.
			ProxySettings{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/foo/../v1", Body: completeBody()},
			"https://api.openai.com/v1/chat/completions",
		},
		{
			// A trailing extra segment still lands on the completion path.
			ProxySettings{Provider: ProviderOpenAI, BaseURL: "https://api.openai.com/v1/", Body: completeBody()},
			"https://api.openai.com/v1/chat/completions",
		},
		{
			ProxySettings{Provider: ProviderAnthropic, BaseURL: "https://api.anthropic.com/v1", APIKey: "sk-ant", Body: json.RawMessage(`{"model":"m","messages":[{"role":"user","content":"x"}],"max_tokens":100}`)},
			"https://api.anthropic.com/v1/messages",
		},
	}
	for _, c := range good {
		got, err := ProxyTarget(c.set, allow)
		if err != nil || got != c.want {
			t.Errorf("ProxyTarget(%+v) = %q, %v; want %q", c.set.Provider, got, err, c.want)
		}
	}

	// A hostname no entry carries is not refused at the door: the address it
	// resolves to is judged at the dial.
	if _, err := ProxyTarget(ProxySettings{
		Provider: ProviderOpenAI, BaseURL: "https://gateway.internal.example/v1", Body: completeBody(),
	}, allow); err != nil {
		t.Errorf("unlisted hostname refused at the door: %v", err)
	}
}

func TestProxyHeaders(t *testing.T) {
	h := ProxyHeaders(ProviderOpenAI, "")
	if len(h) != 0 {
		t.Errorf("keyless openai carries headers: %v", h)
	}
	h = ProxyHeaders(ProviderOpenAI, "sk-1")
	if h["Authorization"] != "Bearer sk-1" {
		t.Errorf("openai auth header = %q", h["Authorization"])
	}
	h = ProxyHeaders(ProviderAnthropic, "sk-ant")
	if h["x-api-key"] != "sk-ant" || h["anthropic-version"] == "" {
		t.Errorf("anthropic headers = %v", h)
	}
	if _, ok := h["Authorization"]; ok {
		t.Error("anthropic must not carry a Bearer header")
	}
}
