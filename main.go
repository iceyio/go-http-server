package main

import (
	"bufio"
	"fmt"
	"log"
	"net"
	"strings"
)

type Request struct {
	Method  string
	Path    string
	Version string
	Headers map[string]string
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
		writeResponse(conn, 400, "Bad Request", "bad request\n")
		return
	}
	log.Println(req.Method, req.Path)

	body := fmt.Sprintf("method: %s\npath: %s\nuser-agent: %s\n",
		req.Method, req.Path, req.Headers["user-agent"])
	writeResponse(conn, 200, "OK", body)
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
	req := &Request{
		Method:  parts[0],
		Path:    parts[1],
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

func writeResponse(conn net.Conn, status int, statusText string, body string) {
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\n", status, statusText)
	fmt.Fprintf(conn, "Content-Type: text/plain\r\n")
	fmt.Fprintf(conn, "Content-Length: %d\r\n", len(body))
	fmt.Fprintf(conn, "Connection: close\r\n")
	fmt.Fprintf(conn, "\r\n")
	fmt.Fprint(conn, body)
}
