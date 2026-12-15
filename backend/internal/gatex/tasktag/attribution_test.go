//go:build unit

package tasktag

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestReadAttribution(t *testing.T) {
	h := func(kv ...string) http.Header {
		out := http.Header{}
		for i := 0; i+1 < len(kv); i += 2 {
			out.Set(kv[i], kv[i+1])
		}
		return out
	}
	cases := []struct {
		name   string
		header http.Header
		host   string
		want   Attribution
	}{
		{"nothing declared", h("User-Agent", "curl/8"), "gw:9001", Attribution{}},
		{"X-AIStack-Title first", h("X-AIStack-Title", "工单助手", "X-Title", "other"), "gw", Attribution{Title: "工单助手"}},
		{"X-Title when the first is empty", h("X-AIStack-Title", "  ", "X-Title", "Cline"), "gw", Attribution{Title: "Cline"}},
		{"X-OpenRouter-Title is not read", h("X-OpenRouter-Title", "or"), "gw", Attribution{}},
		{"referer kept to scheme and host", h("HTTP-Referer", "https://App.Example.com/path/x?q=secret#f"), "gw",
			Attribution{Referer: "https://app.example.com"}},
		{"Referer when HTTP-Referer absent", h("Referer", "http://tool.internal:8080/a"), "gw", Attribution{Referer: "http://tool.internal:8080"}},
		{"self referer (the gateway's own host)", h("Referer", "http://36.103.247.165:9001/v1/chat/completions"), "36.103.247.165:9001",
			Attribution{}},
		{"self referer on another port", h("Referer", "https://gw.example.com/console"), "gw.example.com:9001", Attribution{}},
		{"self referer through a proxy", h("Referer", "https://public.example.com/x", "X-Forwarded-Host", "public.example.com"), "10.0.0.1:9001",
			Attribution{}},
		{"an API address is the request URL again", h("Referer", "http://36.103.247.165:9001/v1/chat/completions"), "10.0.0.1:9001",
			Attribution{}},
		{"not a URL", h("Referer", "my-app"), "gw", Attribution{}},
		{"control characters removed", h("X-Title", "a\x00b\r\nc\x7f"), "gw", Attribution{Title: "abc"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ReadAttribution(c.header, c.host, DefaultTitleHeaders, DefaultRefererHeaders)
			if got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
	long := ReadAttribution(h("X-Title", strings.Repeat("应", 100)), "gw", DefaultTitleHeaders, nil)
	if len(long.Title) > MaxAppTitleBytes || !strings.HasPrefix(strings.Repeat("应", 100), long.Title) {
		t.Fatalf("title not cut on a rune boundary within %d bytes: %d bytes", MaxAppTitleBytes, len(long.Title))
	}
	if RefererHost("https://app.example.com:8443") != "app.example.com" || RefererHost("") != "" {
		t.Fatal("RefererHost")
	}
}

// The header names are configuration: another name counts, the defaults stop
// counting once replaced.
func TestAttributionHeaderNamesConfigured(t *testing.T) {
	v := viper.New()
	v.Set(KeyTitleHeaders, "x-my-app , X-My-App,")
	v.Set(KeyRefererHeaders, []string{"X-App-Url"})
	c := LoadConfig(v)
	if strings.Join(c.TitleHeaders, ",") != "X-My-App" || strings.Join(c.RefererHeaders, ",") != "X-App-Url" {
		t.Fatalf("headers = %v / %v", c.TitleHeaders, c.RefererHeaders)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	h := http.Header{}
	h.Set("X-AIStack-Title", "ignored")
	h.Set("X-My-App", "mine")
	h.Set("Referer", "https://ignored.example.com")
	h.Set("X-App-Url", "https://mine.example.com/x")
	got := ReadAttribution(h, "gw", c.TitleHeaders, c.RefererHeaders)
	if got != (Attribution{Title: "mine", Referer: "https://mine.example.com"}) {
		t.Fatalf("got %+v", got)
	}

	tg := New(NewSettings(DefaultConfig(), nil, nil), nil)
	h = http.Header{}
	h.Set("X-AIStack-Title", "工单助手")
	r := tg.Tag("/v1/chat/completions", h, "gw", []byte(`{"messages":[{"role":"user","content":"hi"}]}`), "client:x", 1, time.Now())
	if r.App.Title != "工单助手" || r.Label.Macro == "" {
		t.Fatalf("tag = %+v", r)
	}

	bad := DefaultConfig()
	bad.TitleHeaders = []string{"bad header"}
	if bad.Validate() == nil {
		t.Fatal("a header name with a space must be refused")
	}
}

func TestLoadConfig(t *testing.T) {
	c := LoadConfig(viper.New())
	if !c.Enabled || c.Sample.Rate != DefaultSampleRate || c.Validate() != nil {
		t.Fatalf("defaults = %+v", c)
	}
	v := viper.New()
	v.Set(KeyEnabled, false)
	v.Set(KeySampleRate, 1.5)
	c = LoadConfig(v)
	if c.Enabled {
		t.Fatalf("read = %+v", c)
	}
	if c.Validate() == nil {
		t.Fatal("a sample rate above 1 must be refused")
	}
	if New(NewSettings(c, nil, nil), nil).Tag("/v1/embeddings", nil, "gw", nil, "", 0, time.Now()) != (Result{}) {
		t.Fatal("a disabled tagger must not label")
	}
}
