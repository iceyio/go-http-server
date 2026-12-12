package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"mime"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Request struct {
	Method  string
	Path    string
	Query   string
	Version string
	Headers map[string]string
	Body    []byte
}

type Response struct {
	Status  int
	Headers map[string]string
	Body    string
}

const (
	maxBodySize    = 1 << 20 // 1mb
	maxHeaders     = 100
	requestTimeout = 10 * time.Second
	staticDir      = "public"
)

var (
	errBodyTooLarge   = errors.New("body too large")
	errHeaderTooLarge = errors.New("header too large")
)

type handlerFunc func(req *Request) Response

var routes = map[string]map[string]handlerFunc{
	"/": {
		"GET": homeHandler,
	},
	"/request": {
		"GET": requestHandler,
	},
	"/echo": {
		"POST": echoHandler,
	},
	"/static/": {
		"GET": staticHandler,
	},
}

var statusText = map[int]string{
	200: "OK",
	400: "Bad Request",
	404: "Not Found",
	405: "Method Not Allowed",
	413: "Content Too Large",
	431: "Request Header Fields Too Large",
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, err := net.Listen("tcp", ":8080")
	if err != nil {
		log.Fatal(err)
	}
	log.Println("listening to :8080")

	go func() {
		<-ctx.Done()
		stop() // second ctrl+c kills it for real
		log.Println("shutting down")
		ln.Close()
	}()

	var wg sync.WaitGroup
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				break
			}
			log.Println("accept", err)
			continue
		}
		wg.Go(func() { handle(ctx, conn) })
	}
	wg.Wait()
	log.Println("bye")
}

func handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()

	// on shutdown, kick out anyone just sitting idle
	stop := context.AfterFunc(ctx, func() {
		conn.SetReadDeadline(time.Now())
	})
	defer stop()

	reader := bufio.NewReader(conn)
	for {
		conn.SetDeadline(time.Now().Add(requestTimeout))
		if ctx.Err() != nil {
			return
		}

		req, err := readRequest(reader)
		if err != nil {
			switch {
			case errors.Is(err, io.EOF), errors.Is(err, os.ErrDeadlineExceeded):
				// client left or went quiet, just drop it
			case errors.Is(err, errBodyTooLarge):
				log.Println("bad request:", err)
				writeResponse(conn, Response{Status: 413, Body: "body too large\n"}, false)
			case errors.Is(err, errHeaderTooLarge):
				log.Println("bad request:", err)
				writeResponse(conn, Response{Status: 431, Body: "headers too large\n"}, false)
			default:
				log.Println("bad request:", err)
				writeResponse(conn, Response{Status: 400, Body: "bad request\n"}, false)
			}
			return
		}
		log.Println(req.Method, req.Path)

		keepAlive := ctx.Err() == nil && req.Version == "HTTP/1.1" &&
			!strings.EqualFold(req.Headers["connection"], "close")

		route := req.Path
		if strings.HasPrefix(route, "/static/") {
			route = "/static/"
		}

		methods, ok := routes[route]
		if !ok {
			writeResponse(conn, Response{Status: 404, Body: "not found\n"}, keepAlive)
		} else if handler, ok := methods[req.Method]; !ok {
			allow := strings.Join(slices.Sorted(maps.Keys(methods)), ", ")
			writeResponse(conn, Response{
				Status:  405,
				Headers: map[string]string{"Allow": allow},
				Body:    "method not allowed\n",
			}, keepAlive)
		} else {
			writeResponse(conn, handler(req), keepAlive)
		}

		if !keepAlive {
			return
		}
	}
}

func homeHandler(req *Request) Response {
	return Response{Status: 200, Body: "home\n"}
}

func requestHandler(req *Request) Response {
	body := fmt.Sprintf("method: %s\npath: %s\nquery: %s\nuser-agent: %s\n",
		req.Method, req.Path, req.Query, req.Headers["user-agent"])
	return Response{Status: 200, Body: body}
}

func echoHandler(req *Request) Response {
	return Response{Status: 200, Body: string(req.Body)}
}

func staticHandler(req *Request) Response {
	name := strings.TrimPrefix(req.Path, "/static/")

	// os.Root won't let "../" get outside the folder
	root, err := os.OpenRoot(staticDir)
	if err != nil {
		log.Println("static:", err)
		return Response{Status: 404, Body: "not found\n"}
	}
	defer root.Close()

	// loads the whole file, fine for small stuff
	data, err := root.ReadFile(name)
	if err != nil {
		log.Println("static:", err)
		return Response{Status: 404, Body: "not found\n"}
	}

	contentType := mime.TypeByExtension(filepath.Ext(name))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	return Response{
		Status:  200,
		Headers: map[string]string{"Content-Type": contentType},
		Body:    string(data),
	}
}

func readRequest(reader *bufio.Reader) (*Request, error) {
	line, err := readLine(reader)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(line, " ")
	if len(parts) != 3 || !strings.HasPrefix(parts[2], "HTTP/") {
		return nil, fmt.Errorf("malformed request line: %q", line)
	}
	path, query, _ := strings.Cut(parts[1], "?")
	req := &Request{
		Method:  parts[0],
		Path:    path,
		Query:   query,
		Version: parts[2],
		Headers: map[string]string{},
	}

	for i := 0; ; i++ {
		line, err := readLine(reader)
		if err != nil {
			return nil, err
		}
		if line == "" {
			break
		}
		if i == maxHeaders {
			return nil, errHeaderTooLarge
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("malformed header: %q", line)
		}
		req.Headers[strings.ToLower(name)] = strings.TrimSpace(value)
	}

	if cl, ok := req.Headers["content-length"]; ok {
		n, err := strconv.Atoi(cl)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("bad content-length: %q", cl)
		}
		if n > maxBodySize {
			return nil, errBodyTooLarge
		}
		req.Body = make([]byte, n)
		if _, err := io.ReadFull(reader, req.Body); err != nil {
			return nil, err
		}
	}
	return req, nil
}

// reads one line, bails if it's over 4kb
func readLine(reader *bufio.Reader) (string, error) {
	line, err := reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", errHeaderTooLarge
	}
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(line), "\r\n"), nil
}

func writeResponse(conn net.Conn, res Response, keepAlive bool) {
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\n", res.Status, statusText[res.Status])
	if _, ok := res.Headers["Content-Type"]; !ok {
		fmt.Fprintf(conn, "Content-Type: text/plain\r\n")
	}
	fmt.Fprintf(conn, "Content-Length: %d\r\n", len(res.Body))
	if keepAlive {
		fmt.Fprintf(conn, "Connection: keep-alive\r\n")
	} else {
		fmt.Fprintf(conn, "Connection: close\r\n")
	}
	for name, value := range res.Headers {
		fmt.Fprintf(conn, "%s: %s\r\n", name, value)
	}
	fmt.Fprintf(conn, "\r\n")
	fmt.Fprint(conn, res.Body)
}
