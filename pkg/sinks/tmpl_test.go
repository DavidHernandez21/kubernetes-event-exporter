package sinks

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/kube"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestLayoutConvert(t *testing.T) {
	ev := &kube.EnhancedEvent{}
	ev.Namespace = "default"
	ev.Type = "Warning"
	ev.InvolvedObject.Kind = "Pod"
	ev.InvolvedObject.Name = "nginx-server-123abc-456def"
	ev.Message = "Successfully pulled image \"nginx:latest\""
	ev.FirstTimestamp = v1.Time{Time: time.Now()}

	// Because Go, when parsing yaml, its []interface, not []string
	var tagz any
	tagz = make([]any, 2)
	tagz.([]any)[0] = "sre"
	tagz.([]any)[1] = "ops"

	layout := map[string]any{
		"details": map[any]any{
			"message":   "{{ .Message }}",
			"kind":      "{{ .InvolvedObject.Kind }}",
			"name":      "{{ .InvolvedObject.Name }}",
			"namespace": "{{ .Namespace }}",
			"type":      "{{ .Type }}",
			"tags":      tagz,
		},
		"eventType": "kube-event",
		"region":    "us-west-2",
		"createdAt": "{{ .GetTimestampMs }}", // TODO: Test Int casts
	}

	res, err := convertLayoutTemplate(layout, ev)
	require.NoError(t, err)
	require.Equal(t, res["eventType"], "kube-event")

	val, ok := res["details"].(map[string]any)

	require.True(t, ok, "cannot cast to event")

	val2, ok2 := val["message"].(string)
	require.True(t, ok2, "cannot cast message to string")

	require.Equal(t, val2, ev.Message)
}

func TestCompiledLayoutRendering(t *testing.T) {
	layout := map[string]any{
		"details": map[any]any{
			"message": "{{ .Message | upper }}",
			"items":   []any{"constant", "{{ .Reason }}"},
		},
	}
	templates := newTemplateSet(layout)
	ev := &kube.EnhancedEvent{Message: "hello"}
	ev.Reason = "Created"

	got, err := templates.convertLayoutTemplate(layout, ev)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"details": map[string]any{"message": "HELLO", "items": []any{"constant", "Created"}},
	}, got)
}

func TestCompiledTemplateErrors(t *testing.T) {
	for _, text := range []string{"{{", "{{ .MissingField }}"} {
		t.Run(text, func(t *testing.T) {
			templates := newTemplateSet(text)
			_, expected := GetString(&kube.EnhancedEvent{}, text)
			_, err := templates.getString(&kube.EnhancedEvent{}, text)
			require.Error(t, expected)
			require.EqualError(t, err, expected.Error())
		})
	}
}

func TestCompiledTemplateConcurrentExecution(t *testing.T) {
	const text = "{{ .Message | upper }}"
	templates := newTemplateSet(text)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		wg.Go(func() {
			ev := &kube.EnhancedEvent{Message: fmt.Sprintf("event-%d", i)}
			got, err := templates.getString(ev, text)
			if err != nil {
				errs <- err
			} else if want := fmt.Sprintf("EVENT-%d", i); got != want {
				errs <- fmt.Errorf("got %q, want %q", got, want)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func BenchmarkTemplateRendering(b *testing.B) {
	const text = "{{ .Message | upper }}"
	ev := &kube.EnhancedEvent{Message: "event message"}
	templates := newTemplateSet(text)
	b.Run("reparse", func(b *testing.B) {
		for b.Loop() {
			if _, err := GetString(ev, text); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("compiled", func(b *testing.B) {
		for b.Loop() {
			if _, err := templates.getString(ev, text); err != nil {
				b.Fatal(err)
			}
		}
	})
}
