//go:build !pig_strip_bedrock_converse_stream

package bedrock

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/MichaelKinsy/PiG/ai"
)

// bedrockObservationProvider builds a provider that streams from the fixture server on port.
func bedrockObservationProvider(port string) *BedrockProvider {
	return NewBedrockProviderWithModel(ai.Model{
		ID: "probe", DisplayName: "probe",
		ProviderMeta: ai.ProviderMetadata{ProviderID: "probe-provider", API: ai.APIBedrockConverseStream, BaseURL: "http://127.0.0.1:" + port},
		Capabilities: ai.ModelCapabilities{ContextWindow: 4096, MaxOutputTokens: 256},
	})
}

// bedrockFixtureServer answers one ConverseStream request with a chosen delivery: buffered is one write; pending and
// split write the headers with the first bytes and the rest after release. It answers only after open, so that the
// consumer waits on the stream first, as Pi's `for await` does.
type bedrockFixtureServer struct {
	listener net.Listener
	first    []byte
	rest     []byte
	buffered bool
	open     chan struct{}
	release  chan struct{}
	done     chan struct{}
	err      chan error
}

func newBedrockFixtureServer(t testing.TB, first, rest []byte, buffered bool) *bedrockFixtureServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &bedrockFixtureServer{listener: listener, first: first, rest: rest, buffered: buffered, open: make(chan struct{}), release: make(chan struct{}), done: make(chan struct{}), err: make(chan error, 1)}
	go server.serve()
	t.Cleanup(func() {
		_ = listener.Close()
		server.releaseOnce()
		<-server.done
	})
	return server
}

var bedrockReleaseMu sync.Mutex

func (server *bedrockFixtureServer) releaseOnce() {
	bedrockReleaseMu.Lock()
	defer bedrockReleaseMu.Unlock()
	select {
	case <-server.release:
	default:
		close(server.release)
	}
}

func (server *bedrockFixtureServer) openOnce() {
	bedrockReleaseMu.Lock()
	defer bedrockReleaseMu.Unlock()
	select {
	case <-server.open:
	default:
		close(server.open)
	}
}

func (server *bedrockFixtureServer) serve() {
	defer close(server.done)
	conn, err := server.listener.Accept()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	request, err := http.ReadRequest(reader)
	if err != nil {
		server.err <- err
		return
	}
	_, _ = io.Copy(io.Discard, request.Body)
	<-server.open
	head := "HTTP/1.1 200 OK\r\nContent-Type: application/vnd.amazon.eventstream\r\nX-Amzn-Requestid: req-1\r\n"
	if server.buffered {
		body := append(append([]byte{}, server.first...), server.rest...)
		_, _ = conn.Write(append([]byte(head+"Content-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"), body...))
		return
	}
	chunk := func(data []byte) []byte {
		return append(append([]byte(fmt.Sprintf("%x\r\n", len(data))), data...), "\r\n"...)
	}
	_, _ = conn.Write(append([]byte(head+"Transfer-Encoding: chunked\r\n\r\n"), chunk(server.first)...))
	<-server.release
	_, _ = conn.Write(append(chunk(server.rest), "0\r\n\r\n"...))
}
