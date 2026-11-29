package crawler

import (
	"fmt"
	"sync"
)

// Result holds the return value and error of a singleflight call
type Result struct {
	Val any
	Err error
}

// call is an in-flight or completed singleflight function call
type call struct {
	wg    sync.WaitGroup
	val   any
	err   error
	chans []chan Result
}

// SingleFlight suppresses duplicate concurrent function calls for the same key.
type SingleFlight struct {
	mu sync.Mutex
	m  map[string]*call
}

func NewSingleFlight() *SingleFlight {
	return &SingleFlight{
		m: make(map[string]*call),
	}
}

// DoChan executes and returns a channel that will receive the result when the function completes.
// If another call with the same key is already in-flight, it attaches a channel listener.
func (g *SingleFlight) DoChan(key string, fn func() (any, error)) <-chan Result {
	ch := make(chan Result, 1)

	g.mu.Lock()
	if g.m == nil {
		g.m = make(map[string]*call)
	}
	if c, ok := g.m[key]; ok {
		c.chans = append(c.chans, ch)
		g.mu.Unlock()
		return ch
	}

	c := &call{chans: []chan Result{ch}}
	c.wg.Add(1)
	g.m[key] = c
	g.mu.Unlock()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				c.err = fmt.Errorf("singleflight panic: %v", r)
			}
			c.wg.Done()

			g.mu.Lock()
			delete(g.m, key)
			for _, listener := range c.chans {
				listener <- Result{Val: c.val, Err: c.err}
				close(listener)
			}
			g.mu.Unlock()
		}()

		c.val, c.err = fn()
	}()

	return ch
}

// Do executes and returns the results of the given function, making
// sure that only one execution is in-flight for a given key at a time.
// If a duplicate comes in, the duplicate caller waits for the original to complete
// and receives the same results.
func (g *SingleFlight) Do(key string, fn func() (any, error)) (any, error) {
	ch := g.DoChan(key, fn)
	res := <-ch
	return res.Val, res.Err
}
