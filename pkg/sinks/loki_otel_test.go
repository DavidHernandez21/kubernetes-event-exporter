package sinks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/kube"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

var lokiTestSpanExporter *tracetest.InMemoryExporter

func TestMain(m *testing.M) {
	lokiTestSpanExporter = tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(lokiTestSpanExporter))
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})

	code := m.Run()
	_ = provider.Shutdown(context.Background())
	os.Exit(code)
}

func TestLokiSendEmitsChildHTTPSpan(t *testing.T) {
	lokiTestSpanExporter.Reset()
	var traceparent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceparent = r.Header.Get("Traceparent")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	sink, err := NewLoki(&LokiConfig{URL: server.URL})
	require.NoError(t, err)

	parentContext, parentSpan := otel.Tracer("test").Start(context.Background(), "kubernetes.event.sink")
	err = sink.Send(parentContext, &kube.EnhancedEvent{Message: "hello"})
	parentSpan.End()
	require.NoError(t, err)

	spans := lokiTestSpanExporter.GetSpans()
	require.Len(t, spans, 2)
	var parent, httpSpan tracetest.SpanStub
	var foundParent, foundHTTP bool
	for _, candidate := range spans {
		switch {
		case candidate.Name == "kubernetes.event.sink":
			parent, foundParent = candidate, true
		case candidate.SpanKind == trace.SpanKindClient:
			httpSpan, foundHTTP = candidate, true
		}
	}

	require.True(t, foundParent, "parent span not found")
	require.True(t, foundHTTP, "HTTP client span not found")
	require.Equal(t, parent.SpanContext.TraceID(), httpSpan.SpanContext.TraceID())
	require.Equal(t, parent.SpanContext.SpanID(), httpSpan.Parent.SpanID())
	require.NotEmpty(t, traceparent)
	require.True(t, strings.HasPrefix(traceparent, "00-"))
	assertLokiSpanAttribute(t, httpSpan, "http.request.method", "POST")
	assertLokiSpanAttribute(t, httpSpan, "server.address", "127.0.0.1")
}

func TestLokiTemplateHeadersAndLayout(t *testing.T) {
	type receivedRequest struct {
		header http.Header
		body   LokiMsg
		err    error
	}
	requests := make(chan receivedRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body LokiMsg
		err := json.NewDecoder(r.Body).Decode(&body)
		requests <- receivedRequest{header: r.Header.Clone(), body: body, err: err}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	cfg := &LokiConfig{
		URL: server.URL,
		Headers: map[string]string{
			"X-Rendered": "{{ .Message | upper }}",
			"X-Invalid":  "{{",
			"X-Missing":  "{{ .MissingField }}",
		},
		Layout: map[string]any{"message": "{{ .Message }}"},
	}
	sink, err := NewLoki(cfg)
	require.NoError(t, err)
	defer sink.Close()

	require.NoError(t, sink.Send(context.Background(), &kube.EnhancedEvent{Message: "hello"}))
	request := <-requests
	require.NoError(t, request.err)
	require.Equal(t, "HELLO", request.header.Get("X-Rendered"))
	require.Equal(t, "{{", request.header.Get("X-Invalid"))
	require.Equal(t, "{{ .MissingField }}", request.header.Get("X-Missing"))
	require.Len(t, request.body.Streams, 1)
	require.Len(t, request.body.Streams[0].Values, 1)
	require.Len(t, request.body.Streams[0].Values[0], 2)
	require.JSONEq(t, `{"message":"hello"}`, request.body.Streams[0].Values[0][1])
}

func TestLokiInvalidLayoutFailsOnSend(t *testing.T) {
	sink, err := NewLoki(&LokiConfig{Layout: map[string]any{"message": "{{"}})
	require.NoError(t, err)
	defer sink.Close()
	require.Error(t, sink.Send(context.Background(), &kube.EnhancedEvent{}))
}

func assertLokiSpanAttribute(t *testing.T, span tracetest.SpanStub, key, want string) {
	t.Helper()
	for _, attribute := range span.Attributes {
		if string(attribute.Key) == key {
			require.Equal(t, want, attribute.Value.AsString())
			return
		}
	}
	t.Fatalf("attribute %q not found", key)
}
