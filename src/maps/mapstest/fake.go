// Package mapstest is the fake-server kit for maps adapter tests. A real
// provider's adapter is tested by pointing it at Server instead of the
// company's API: queue the answers the company would give, call the adapter,
// then check what it sent. No test ever calls a real maps company.
package mapstest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// Request is one request the fake received.
type Request struct {
	Method   string
	Path     string
	RawQuery string
	Header   http.Header
	Body     []byte
}

// Response is one queued answer. Delay holds the answer back (to test the
// client timeout); a zero Status means 200.
type Response struct {
	Status int
	Body   string
	Header http.Header
	Delay  time.Duration
}

// JSON is a 200 answer with a JSON body.
func JSON(body string) Response {
	return Response{Status: http.StatusOK, Body: body, Header: http.Header{"Content-Type": {"application/json"}}}
}

// Status is an answer with only a status code and a short body.
func Status(status int) Response {
	return Response{Status: status, Body: `{"error":"fake"}`}
}

// Server answers queued Responses in order; when the queue is empty it
// answers 500, so a test that sends more requests than it expected fails.
type Server struct {
	*httptest.Server
	mu        sync.Mutex
	queue     []Response
	requests  []Request
	unblocked chan struct{}
}

// New starts a fake that is closed when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	server := &Server{unblocked: make(chan struct{})}
	server.Server = httptest.NewServer(http.HandlerFunc(server.serve))
	t.Cleanup(func() {
		close(server.unblocked)
		server.Close()
	})
	return server
}

// Enqueue adds answers to the end of the queue.
func (server *Server) Enqueue(responses ...Response) {
	server.mu.Lock()
	defer server.mu.Unlock()
	server.queue = append(server.queue, responses...)
}

// Requests returns copies of the requests received so far.
func (server *Server) Requests() []Request {
	server.mu.Lock()
	defer server.mu.Unlock()
	return append([]Request(nil), server.requests...)
}

func (server *Server) serve(writer http.ResponseWriter, request *http.Request) {
	body, _ := io.ReadAll(request.Body)
	server.mu.Lock()
	server.requests = append(server.requests, Request{
		Method: request.Method, Path: request.URL.Path, RawQuery: request.URL.RawQuery,
		Header: request.Header.Clone(), Body: body,
	})
	response := Response{Status: http.StatusInternalServerError, Body: `{"error":"no queued response"}`}
	if len(server.queue) > 0 {
		response = server.queue[0]
		server.queue = server.queue[1:]
	}
	server.mu.Unlock()
	if response.Delay > 0 {
		select {
		case <-time.After(response.Delay):
		case <-request.Context().Done():
			return
		case <-server.unblocked:
			return
		}
	}
	for name, values := range response.Header {
		for _, value := range values {
			writer.Header().Add(name, value)
		}
	}
	status := response.Status
	if status == 0 {
		status = http.StatusOK
	}
	writer.WriteHeader(status)
	_, _ = io.WriteString(writer, response.Body)
}
