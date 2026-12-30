package config

import (
	"fmt"
	"net"
	"net/url"
)

type DBConfig struct {
	Host     string
	Port     string
	User     string
	Password string
	Name     string
	SSLMode  string
}

func (c DBConfig) DSN() string {
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.User, c.Password),
		Host:   net.JoinHostPort(c.Host, c.Port),
		Path:   "/" + c.Name,
	}
	if c.SSLMode != "" {
		q := url.Values{}
		q.Set("sslmode", c.SSLMode)
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func (c DBConfig) String() string {
	return fmt.Sprintf("{Host:%s Port:%s User:%s Password:%s Name:%s SSLMode:%s}",
		c.Host, c.Port, c.User, maskSecret(c.Password), c.Name, c.SSLMode)
}

func (c DBConfig) GoString() string {
	return fmt.Sprintf("config.DBConfig{Host:%q, Port:%q, User:%q, Password:%q, Name:%q, SSLMode:%q}",
		c.Host, c.Port, c.User, maskSecret(c.Password), c.Name, c.SSLMode)
}
