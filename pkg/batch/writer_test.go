package batch

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
)

type recordedBatches struct {
	mu    sync.Mutex
	items [][]int
}

func (r *recordedBatches) append(items []int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append(r.items, slices.Clone(items))
}

func (r *recordedBatches) snapshot() [][]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.items)
}

func TestSimpleWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := WriterConfig{
			BatchSize:  10,
			MaxRetries: 3,
			Interval:   time.Second * 2,
		}

		var allItems []int
		w := NewWriter(cfg, func(ctx context.Context, items []int) []bool {
			resp := make([]bool, len(items))
			for idx := range resp {
				resp[idx] = true
			}

			allItems = items
			return resp
		})

		w.Start()
		w.Submit(1, 2, 3, 4, 5, 6, 7)
		synctest.Wait()
		assert.Len(t, allItems, 0)
		w.Stop()

		assert.Len(t, allItems, 7)
		for i := range 7 {
			assert.Equal(t, allItems[i], i+1)
		}
	})
}

func TestCorrectnessManyTimes(t *testing.T) {
	// Surely this is not the proper way to do it but anyways
	for range 10000 {
		TestSimpleWriter(t)
	}
}

func TestLargerThanBatchSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := WriterConfig{
			BatchSize:  3,
			MaxRetries: 3,
			Interval:   time.Second * 2,
		}

		allItems := make([][]int, 0)
		w := NewWriter(cfg, func(ctx context.Context, items []int) []bool {
			resp := make([]bool, len(items))
			for idx := range resp {
				resp[idx] = true
			}

			allItems = append(allItems, items)
			return resp
		})

		w.Start()
		w.Submit(1, 2, 3, 4, 5, 6, 7)
		w.Stop()

		assert.Len(t, allItems, 3)
		assert.Equal(t, allItems[0], []int{1, 2, 3})
		assert.Equal(t, allItems[1], []int{4, 5, 6})
		assert.Equal(t, allItems[2], []int{7})
	})
}

func TestSimpleInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := WriterConfig{
			BatchSize:  5,
			MaxRetries: 3,
			Interval:   time.Millisecond * 20,
		}

		var allItems recordedBatches
		w := NewWriter(cfg, func(ctx context.Context, items []int) []bool {
			resp := make([]bool, len(items))
			for idx := range resp {
				resp[idx] = true
			}

			allItems.append(items)
			return resp
		})

		w.Start()
		w.Submit(1, 2)
		synctest.Sleep(time.Millisecond * 5)
		assert.Empty(t, allItems.snapshot())

		synctest.Sleep(time.Millisecond * 50)
		assert.Equal(t, [][]int{{1, 2}}, allItems.snapshot())

		w.Stop()
		assert.Len(t, allItems.snapshot(), 1)
	})
}

func TestIntervalComplex(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := WriterConfig{
			BatchSize:  5,
			MaxRetries: 3,
			Interval:   time.Millisecond * 20,
		}

		var allItems recordedBatches
		w := NewWriter(cfg, func(ctx context.Context, items []int) []bool {
			resp := make([]bool, len(items))
			for idx := range resp {
				resp[idx] = true
			}

			allItems.append(items)
			return resp
		})

		w.Start()
		w.Submit(1, 2)
		synctest.Sleep(time.Millisecond * 5)
		w.Submit(3, 4)
		assert.Empty(t, allItems.snapshot())

		synctest.Sleep(time.Millisecond * 50)
		assert.Equal(t, [][]int{{1, 2, 3, 4}}, allItems.snapshot())

		w.Stop()
		assert.Len(t, allItems.snapshot(), 1)
	})
}

func TestIntervalComplexAfterFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := WriterConfig{
			BatchSize:  5,
			MaxRetries: 3,
			Interval:   time.Millisecond * 20,
		}

		var allItems recordedBatches
		w := NewWriter(cfg, func(ctx context.Context, items []int) []bool {
			resp := make([]bool, len(items))
			for idx := range resp {
				resp[idx] = true
			}

			allItems.append(items)
			return resp
		})

		w.Start()
		w.Submit(1, 2)
		synctest.Sleep(time.Millisecond * 5)
		w.Submit(3, 4)
		assert.Empty(t, allItems.snapshot())

		synctest.Sleep(time.Millisecond * 50)
		assert.Equal(t, [][]int{{1, 2, 3, 4}}, allItems.snapshot())

		w.Submit(5, 6, 7)
		w.Stop()

		assert.Equal(t, [][]int{{1, 2, 3, 4}, {5, 6, 7}}, allItems.snapshot())
	})
}

func TestRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := WriterConfig{
			BatchSize:  5,
			MaxRetries: 3,
			Interval:   time.Millisecond * 10,
		}

		var allItems recordedBatches
		w := NewWriter(cfg, func(ctx context.Context, items []int) []bool {
			resp := make([]bool, len(items))
			for idx := range resp {
				resp[idx] = items[idx] != 2
			}

			allItems.append(items)
			return resp
		})

		w.Start()
		w.Submit(1, 2, 3)
		synctest.Wait()
		assert.Empty(t, allItems.snapshot())

		synctest.Sleep(time.Millisecond * 200)
		assert.Equal(t, [][]int{{1, 2, 3}, {2}, {2}, {2}}, allItems.snapshot())
		w.Stop()
	})
}
