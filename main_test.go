package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/exporter"
	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/kube"
	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/metrics"
	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/setup"
	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/sinks"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
)

type tracingTestSink struct {
	sinks.Sink
	counter prometheus.Counter
	context context.Context
}

func (s *tracingTestSink) Send(ctx context.Context, event *kube.EnhancedEvent) error {
	s.context = ctx
	metrics.IncWithTrace(ctx, s.counter)
	return s.Sink.Send(ctx, event)
}

type tracingDeliverySink struct {
	deliveries chan context.Context
}

func (s *tracingDeliverySink) Send(ctx context.Context, _ *kube.EnhancedEvent) error {
	s.deliveries <- ctx
	return nil
}

func (s *tracingDeliverySink) Close() {}

func TestTracingConfig(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "ftp://invalid")
	for _, tc := range []struct {
		name     string
		config   string
		disabled bool
	}{
		{name: "default", config: "{}"},
		{name: "explicitly enabled", config: "disableTracing: false"},
		{name: "disabled", config: "disableTracing: true", disabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := setup.ParseConfigFromBytes([]byte(tc.config))
			require.NoError(t, err)
			require.Equal(t, tc.disabled, cfg.DisableTracing)

			shutdown, err := initializeTracing(context.Background(), cfg.DisableTracing)
			if tc.disabled {
				require.NoError(t, err)
				require.Nil(t, shutdown)
			} else {
				require.ErrorContains(t, err, "unsupported OTLP endpoint scheme")
			}
		})
	}
}

func TestDisabledTracingDeliversEventsWithoutTrace(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "ftp://invalid")
	cfg, err := setup.ParseConfigFromBytes([]byte("disableTracing: true"))
	require.NoError(t, err)
	shutdown, err := initializeTracing(context.Background(), cfg.DisableTracing)
	require.NoError(t, err)
	require.Nil(t, shutdown)

	headers := make(chan http.Header, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	loki, err := sinks.NewLoki(&sinks.LokiConfig{URL: server.URL})
	require.NoError(t, err)
	sink := &tracingTestSink{
		Sink:    loki,
		counter: prometheus.NewCounter(prometheus.CounterOpts{Name: "disabled_tracing_test_total"}),
	}
	registry := &exporter.SyncRegistry{}
	registry.Register("loki", sink, exporter.ReceiverOptions{})
	defer registry.Close()
	cfg.Route = exporter.Route{Match: []exporter.Rule{{Receiver: "loki"}}}
	engine := exporter.NewEngine(&cfg, registry)

	engine.OnEvent(&kube.EnhancedEvent{Message: "test event"})

	require.NotNil(t, sink.context)
	require.False(t, trace.SpanContextFromContext(sink.context).IsValid())
	require.Empty(t, (<-headers).Get("Traceparent"))
	metric := &dto.Metric{}
	require.NoError(t, sink.counter.Write(metric))
	require.Equal(t, float64(1), metric.GetCounter().GetValue())
	require.Nil(t, metric.GetCounter().Exemplar)
}

func TestDisabledTracingChannelDelivery(t *testing.T) {
	shutdown, err := initializeTracing(context.Background(), true)
	require.NoError(t, err)
	require.Nil(t, shutdown)

	for _, tc := range []struct {
		name    string
		options exporter.ReceiverOptions
	}{
		{name: "unbounded"},
		{name: "bounded", options: exporter.ReceiverOptions{EnableBoundedQueue: true, QueueCapacity: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := &exporter.ChannelBasedReceiverRegistry{}
			sink := &tracingDeliverySink{deliveries: make(chan context.Context, 1)}
			registry.Register("sink", sink, tc.options)
			defer registry.Close()
			engine := exporter.NewEngine(&exporter.Config{
				DisableTracing: true,
				Route:          exporter.Route{Match: []exporter.Rule{{Receiver: "sink"}}},
			}, registry)

			engine.OnEvent(&kube.EnhancedEvent{Message: "test event"})

			ctx := <-sink.deliveries
			require.False(t, trace.SpanContextFromContext(ctx).IsValid())
		})
	}
}
