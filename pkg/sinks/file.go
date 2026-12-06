package sinks

import (
	"context"
	"encoding/json"
	"io"

	"github.com/DavidHernandez21/kubernetes-event-exporter/pkg/kube"
	"gopkg.in/natefinch/lumberjack.v2"
)

type FileConfig struct {
	Layout     map[string]any `yaml:"layout"`
	Path       string         `yaml:"path"`
	MaxSize    int            `yaml:"maxsize"`
	MaxAge     int            `yaml:"maxage"`
	MaxBackups int            `yaml:"maxbackups"`
	DeDot      bool           `yaml:"deDot"`
}

func (f *FileConfig) Validate() error {
	return nil
}

type File struct {
	writer    io.WriteCloser
	encoder   *json.Encoder
	layout    map[string]any
	templates templateSet
	DeDot     bool
}

func NewFileSink(config *FileConfig) (*File, error) {
	writer := &lumberjack.Logger{
		Filename:   config.Path,
		MaxSize:    config.MaxSize,
		MaxBackups: config.MaxBackups,
		MaxAge:     config.MaxAge,
	}

	return &File{
		writer:    writer,
		encoder:   json.NewEncoder(writer),
		layout:    config.Layout,
		templates: newTemplateSet(config.Layout),
		DeDot:     config.DeDot,
	}, nil
}

func (f *File) Close() {
	_ = f.writer.Close()
}

func (f *File) Send(ctx context.Context, ev *kube.EnhancedEvent) error {
	if f.DeDot {
		de := ev.DeDot()
		ev = &de
	}
	if f.layout == nil {
		return f.encoder.Encode(ev)
	}

	res, err := f.templates.convertLayoutTemplate(f.layout, ev)
	if err != nil {
		return err
	}

	return f.encoder.Encode(res)
}
