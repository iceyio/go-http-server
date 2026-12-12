package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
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

const (
	maxBodySize    = 1 << 20 // 1mb
	maxHeaders     = 100
	requestTimeout = 10 * time.Second
)

var (
	errBodyTooLarge   = errors.New("body too large")
	errHeaderTooLarge = errors.New("header too large")
)

type handlerFunc func(req *Request) (int, string)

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
	ln, err := net.Listen("tcp", ":8080")
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()
	log.Println("listening to :8080")

	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Println("accept", err)
			continue
		}
		go handle(conn)
	}
}

func handle(conn net.Conn) {
	defer conn.Close()

	reader := bufio.NewReader(conn)
	for {
		conn.SetDeadline(time.Now().Add(requestTimeout))

		req, err := readRequest(reader)
		if err != nil {
			switch {
			case errors.Is(err, io.EOF), errors.Is(err, os.ErrDeadlineExceeded):
				// client left or went quiet, just drop it
			case errors.Is(err, errBodyTooLarge):
				log.Println("bad request:", err)
				writeResponse(conn, 413, nil, "body too large\n", false)
			case errors.Is(err, errHeaderTooLarge):
				log.Println("bad request:", err)
				writeResponse(conn, 431, nil, "headers too large\n", false)
			default:
				log.Println("bad request:", err)
				writeResponse(conn, 400, nil, "bad request\n", false)
			}
			return
		}
		log.Println(req.Method, req.Path)

		keepAlive := req.Version == "HTTP/1.1" &&
			!strings.EqualFold(req.Headers["connection"], "close")

		methods, ok := routes[req.Path]
		if !ok {
			writeResponse(conn, 404, nil, "not found\n", keepAlive)
		} else if handler, ok := methods[req.Method]; !ok {
			allow := strings.Join(slices.Sorted(maps.Keys(methods)), ", ")
			writeResponse(conn, 405, map[string]string{"Allow": allow}, "method not allowed\n", keepAlive)
		} else {
			status, body := handler(req)
			writeResponse(conn, status, nil, body, keepAlive)
		}

		if !keepAlive {
			return
		}
	}
}

func homeHandler(req *Request) (int, string) {
	return 200, "home\n"
}

func requestHandler(req *Request) (int, string) {
	body := fmt.Sprintf("method: %s\npath: %s\nquery: %s\nuser-agent: %s\n",
		req.Method, req.Path, req.Query, req.Headers["user-agent"])
	return 200, body
}

func echoHandler(req *Request) (int, string) {
	return 200, string(req.Body)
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

func writeResponse(conn net.Conn, status int, headers map[string]string, body string, keepAlive bool) {
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\n", status, statusText[status])
	fmt.Fprintf(conn, "Content-Type: text/plain\r\n")
	fmt.Fprintf(conn, "Content-Length: %d\r\n", len(body))
	if keepAlive {
		fmt.Fprintf(conn, "Connection: keep-alive\r\n")
	} else {
		fmt.Fprintf(conn, "Connection: close\r\n")
	}
	for name, value := range headers {
		fmt.Fprintf(conn, "%s: %s\r\n", name, value)
	}
	fmt.Fprintf(conn, "\r\n")
	fmt.Fprint(conn, body)
}
