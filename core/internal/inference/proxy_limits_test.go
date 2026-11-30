package inference

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Ady-JK/paladin/core/internal/config"
)

func TestChatRequestSendsProxyOutputLimit(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(fmt.Sprint(streaming), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body["max_tokens"] != float64(64000) {
					t.Errorf("max_tokens = %v, want proxy limit 64000", body["max_tokens"])
				}
				if streaming {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\ndata: [DONE]\n\n")
				} else {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"id":"test","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
				}
			}))
			defer server.Close()
			p := NewOpenAIProviderWithMeta("proxy", "sample", server.URL, "test", config.ModelMeta{MaxOutput: 64000})
			messages := []LlmMessage{{Role: "user", Content: "hello"}}
			var err error
			if streaming {
				err = p.streamChat(context.Background(), "", messages, nil, "s", make(chan Chunk, 16), make(chan struct{}))
			} else {
				_, err = p.completeChat(context.Background(), "", messages, nil, "s")
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
