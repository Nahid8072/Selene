package config

import (
	"context"
	"errors"
	"net"
	"net/url"
	"time"
)

const (
	EnvHTTPAddr     = "SELENE_HTTP_ADDR"
	EnvDatabaseURL  = "SELENE_DATABASE_URL"
	EnvDataDir      = "SELENE_DATA_DIR"
	DefaultHTTPAddr = "127.0.0.1:8080"
)

// ValidateDatabaseURL accepts a PostgreSQL URL whose host is 127.0.0.1,
// or localhost after it resolves only to loopback addresses.
// The returned error never includes the URL.
func ValidateDatabaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return errors.New("database url is invalid")
	}
	host := u.Hostname()
	switch host {
	case "127.0.0.1":
		return nil
	case "localhost":
		return localhostIsLoopback()
	default:
		return errors.New("database host is not loopback")
	}
}

func localhostIsLoopback() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, "localhost")
	if err != nil || len(ips) == 0 {
		return errors.New("database host is not loopback")
	}
	for _, ip := range ips {
		if !ip.IP.IsLoopback() {
			return errors.New("database host is not loopback")
		}
	}
	return nil
}
