package openrouter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	speakapp "github.com/morris-frank/cappy/internal/transform/speak/app"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	return newModelClient(t, DefaultModel, handler)
}

func newModelClient(t *testing.T, model string, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := New("test-api-key", model, WithBaseURL(server.URL), WithHTTPClient(server.Client()))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return client
}

func TestSynthesize_SpeaksInTheChosenModelsVoices(t *testing.T) {
	var got []speechRequest
	client := newModelClient(t, "mistralai/voxtral-mini-tts-3-0", func(w http.ResponseWriter, r *http.Request) {
		var body speechRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		w.Header().Set("Content-Type", livePCM)
		_, _ = w.Write([]byte("pcm"))
	})
	for voice := range 7 {
		if _, err := client.Synthesize(context.Background(), "text", voice); err != nil {
			t.Fatalf("Synthesize() error = %v", err)
		}
	}
	var voices []string
	for _, body := range got {
		if body.Model != "mistralai/voxtral-mini-tts-3-0" {
			t.Errorf("model = %q, want the chosen one", body.Model)
		}
		voices = append(voices, body.Voice)
	}
	if want := "voice_478 voice_485 voice_1787 voice_1788 voice_447 voice_3150 voice_478"; strings.Join(voices, " ") != want {
		t.Errorf("voices = %v, want %s: a seventh speaker shares the first's", voices, want)
	}
}

func TestEveryModelHasAWholeRegisterPair(t *testing.T) {
	for model, names := range voices {
		if len(names) != 2*speakapp.VoicesPerRegister {
			t.Errorf("%s has %d voices, want %d: female first, alternating, VoicesPerRegister each", model, len(names), 2*speakapp.VoicesPerRegister)
		}
	}
}

func TestNew_RefusesAModelItHasNoVoicesFor(t *testing.T) {
	if _, err := New("key", "openai/gpt-4o-mini-tts"); err == nil || !strings.Contains(err.Error(), DefaultModel) {
		t.Fatalf("New() error = %v, want a refusal listing the models", err)
	}
}

// The Content-Type a live answer carried on 2026-10-01.
const livePCM = "audio/pcm;rate=24000;channels=1"

func TestSynthesize_SendsExpectedRequest(t *testing.T) {
	var gotMethod, gotAuth string
	var gotBody speechRequest
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", livePCM)
		_, _ = w.Write([]byte("pcm-bytes"))
	})

	pcm, err := client.Synthesize(context.Background(), "hello world", 0)
	if err != nil {
		t.Fatalf("Synthesize() error = %v, want nil", err)
	}
	if string(pcm) != "pcm-bytes" {
		t.Errorf("pcm = %q, want the body unchanged", pcm)
	}
	if gotMethod != http.MethodPost || gotAuth != "Bearer test-api-key" {
		t.Errorf("method, auth = %q, %q; want POST, Bearer test-api-key", gotMethod, gotAuth)
	}
	want := speechRequest{Model: "google/gemini-3.1-flash-tts-preview", Input: "hello world", Voice: "Kore", ResponseFormat: "pcm"}
	if gotBody != want {
		t.Errorf("body = %+v, want %+v", gotBody, want)
	}
}

func TestSynthesize_RefusesAudioTheWAVWouldMislabel(t *testing.T) {
	for name, contentType := range map[string]string{
		"mp3":       "audio/mpeg",
		"json":      "application/json",
		"48 kHz":    "audio/pcm;rate=48000;channels=1",
		"stereo":    "audio/pcm;rate=24000;channels=2",
		"no header": "",
	} {
		t.Run(name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header()["Content-Type"] = []string{contentType}
				_, _ = w.Write([]byte("bytes"))
			})
			if _, err := client.Synthesize(context.Background(), "text", 0); err == nil {
				t.Fatalf("Synthesize() error = nil, want a refusal of %q", contentType)
			}
		})
	}
}

func TestSynthesize_EmptyAudio(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", livePCM)
	})
	if _, err := client.Synthesize(context.Background(), "text", 0); err == nil || !strings.Contains(err.Error(), "no audio") {
		t.Fatalf("Synthesize() error = %v, want no audio", err)
	}
}

func TestSynthesize_NonOKStatus(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"is a text-to-speech model"}}`))
	})
	_, err := client.Synthesize(context.Background(), "text", 0)
	if err == nil || !strings.Contains(err.Error(), "text-to-speech model") {
		t.Fatalf("Synthesize() error = %v, want the response body quoted", err)
	}
}

// WithBaseURL redirects the endpoint. A test uses it to point at an
// httptest.Server.
func WithBaseURL(endpoint string) Option {
	return func(c *Client) { c.endpoint = endpoint }
}

func TestSynthesize_ABadRequestIsTheProviderRejectingTheText(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Provider blocked this request through content moderation (provider finish reason: PROHIBITED_CONTENT)","code":400}}`))
	})
	_, err := client.Synthesize(context.Background(), "text", 0)
	if !errors.Is(err, speakapp.ErrRejected) || !strings.Contains(err.Error(), "content moderation") || strings.Contains(err.Error(), `"code"`) {
		t.Fatalf("Synthesize() error = %v, want ErrRejected in the provider's words", err)
	}
}
