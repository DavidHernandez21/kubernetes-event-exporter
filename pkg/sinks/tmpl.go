package sinks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sync"
	"text/template"

	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/kube"
	"github.com/Masterminds/sprig/v3"
)

var templateFuncs = sync.OnceValue(sprig.TxtFuncMap)

type compiledTemplate struct {
	template *template.Template
	err      error
}

type templateSet map[string]compiledTemplate

func newTemplateSet(values ...any) templateSet {
	templates := make(templateSet)
	var collect func(any)
	collect = func(value any) {
		switch v := value.(type) {
		case string:
			if _, ok := templates[v]; !ok {
				tmpl, err := template.New("template").Funcs(templateFuncs()).Parse(v)
				templates[v] = compiledTemplate{template: tmpl, err: err}
			}
		case map[string]string:
			for _, item := range v {
				collect(item)
			}
		case map[string]any:
			for _, item := range v {
				collect(item)
			}
		case map[any]any:
			for _, item := range v {
				collect(item)
			}
		case []string:
			for _, item := range v {
				collect(item)
			}
		case []any:
			for _, item := range v {
				collect(item)
			}
		}
	}
	for _, value := range values {
		collect(value)
	}
	return templates
}

func GetString(event *kube.EnhancedEvent, text string) (string, error) {
	tmpl, err := template.New("template").Funcs(templateFuncs()).Parse(text)
	if err != nil {
		return "", err
	}
	return executeTemplate(tmpl, event)
}

func (templates templateSet) getString(event *kube.EnhancedEvent, text string) (string, error) {
	compiled, ok := templates[text]
	if !ok {
		// Configurations can be changed after a sink is constructed.
		return GetString(event, text)
	}
	if compiled.err != nil {
		return "", compiled.err
	}
	return executeTemplate(compiled.template, event)
}

func executeTemplate(tmpl *template.Template, event *kube.EnhancedEvent) (string, error) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, event); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func convertLayoutTemplate(layout map[string]any, ev *kube.EnhancedEvent) (map[string]any, error) {
	return templateSet(nil).convertLayoutTemplate(layout, ev)
}

func (templates templateSet) convertLayoutTemplate(layout map[string]any, ev *kube.EnhancedEvent) (map[string]any, error) {
	result := make(map[string]any, len(layout))

	for key, value := range layout {
		m, err := templates.convertTemplate(value, ev)
		if err != nil {
			return nil, err
		}
		result[key] = m
	}
	return result, nil
}

func (templates templateSet) convertTemplate(value any, ev *kube.EnhancedEvent) (any, error) {
	switch v := value.(type) {
	case string:
		rendered, err := templates.getString(ev, v)
		if err != nil {
			return nil, err
		}

		return rendered, nil
	case map[any]any:
		strKeysMap := make(map[string]any)
		for k, v := range v {
			res, err := templates.convertTemplate(v, ev)
			if err != nil {
				return nil, err
			}
			keyStr, ok := k.(string)
			if !ok {
				return nil, fmt.Errorf("template map key has non-string type %T; only string keys are supported", k)
			}
			strKeysMap[keyStr] = res
		}
		return strKeysMap, nil
	case map[string]any:
		strKeysMap := make(map[string]any)
		for k, v := range v {
			res, err := templates.convertTemplate(v, ev)
			if err != nil {
				return nil, err
			}
			strKeysMap[k] = res
		}
		return strKeysMap, nil
	case []any:
		listConf := make([]any, len(v))
		for i := range v {
			t, err := templates.convertTemplate(v[i], ev)
			if err != nil {
				return nil, err
			}
			listConf[i] = t
		}
		return listConf, nil
	}
	return nil, nil
}

func (templates templateSet) serializeEventWithLayout(layout map[string]any, ev *kube.EnhancedEvent) ([]byte, error) {
	var toSend []byte
	if layout != nil {
		res, err := templates.convertLayoutTemplate(layout, ev)
		if err != nil {
			return nil, err
		}

		toSend, err = json.Marshal(res)
		if err != nil {
			return nil, err
		}
	} else {
		toSend = ev.ToJSON()
	}
	return toSend, nil
}
