package main

import (
	"bufio"
	"fmt"
	"log"
	"maps"
	"net"
	"slices"
	"strings"
)

type Request struct {
	Method  string
	Path    string
	Query   string
	Version string
	Headers map[string]string
}

type handlerFunc func(req *Request) (int, string)

var routes = map[string]map[string]handlerFunc{
	"/": {
		"GET": homeHandler,
	},
	"/request": {
		"GET": requestHandler,
	},
}

var statusText = map[int]string{
	200: "OK",
	400: "Bad Request",
	404: "Not Found",
	405: "Method Not Allowed",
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

	req, err := readRequest(bufio.NewReader(conn))
	if err != nil {
		log.Println("bad request:", err)
		writeResponse(conn, 400, nil, "bad request\n")
		return
	}
	log.Println(req.Method, req.Path)

	methods, ok := routes[req.Path]
	if !ok {
		writeResponse(conn, 404, nil, "not found\n")
		return
	}
	handler, ok := methods[req.Method]
	if !ok {
		allow := strings.Join(slices.Sorted(maps.Keys(methods)), ", ")
		writeResponse(conn, 405, map[string]string{"Allow": allow}, "method not allowed\n")
		return
	}
	status, body := handler(req)
	writeResponse(conn, status, nil, body)
}

func homeHandler(req *Request) (int, string) {
	return 200, "home\n"
}

func requestHandler(req *Request) (int, string) {
	body := fmt.Sprintf("method: %s\npath: %s\nquery: %s\nuser-agent: %s\n",
		req.Method, req.Path, req.Query, req.Headers["user-agent"])
	return 200, body
}

func readRequest(reader *bufio.Reader) (*Request, error) {
	line, err := reader.ReadString('\n')
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimRight(line, "\r\n"), " ")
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

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			return req, nil
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("malformed header: %q", line)
		}
		req.Headers[strings.ToLower(name)] = strings.TrimSpace(value)
	}
}

func writeResponse(conn net.Conn, status int, headers map[string]string, body string) {
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\n", status, statusText[status])
	fmt.Fprintf(conn, "Content-Type: text/plain\r\n")
	fmt.Fprintf(conn, "Content-Length: %d\r\n", len(body))
	fmt.Fprintf(conn, "Connection: close\r\n")
	for name, value := range headers {
		fmt.Fprintf(conn, "%s: %s\r\n", name, value)
	}
	fmt.Fprintf(conn, "\r\n")
	fmt.Fprint(conn, body)
}
