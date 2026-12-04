package main

import (
	"fmt"
	"net/http"
	"time"
)

// now returns the current unix timestamp as a float (Python's time.time()).
func now() float64 {
	return float64(time.Now().UnixNano()) / 1e9
}

// clock renders the local time as HH:MM:SS (like the chat timestamps).
func clock() string {
	return time.Now().Format("15:04:05")
}

// parseUint converts "12" into 12.
func parseUint(s string) (uint, error) {
	var n uint
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("not a number")
		}
		n = n*10 + uint(c-'0')
	}
	return n, nil
}

// parseInt converts "12" into 12 (negative numbers not needed here).
func parseInt(s string) (int, error) {
	u, err := parseUint(s)
	return int(u), err
}

// middleware is a function that wraps an http.Handler.
type middleware func(http.Handler) http.Handler

// chain applies middlewares from left (outermost) to right.
func chain(h http.Handler, mws ...middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}
