package checkpoint

import (
	"errors"
	"net/url"
	"strings"

	"github.com/USA-RedDragon/trainsink/internal/web"
)

//go:generate go tool configulator -type Config

type Config struct {
	URL   string `name:"url" required:"true" description:"Trainsink base URL"`
	Token string `name:"token" flag:"-" required:"true" secret:"true" description:"Bearer token"`
	Run   string `name:"run" required:"true" description:"Registered run name"`
	RunID int32  `name:"run-id" required:"true" description:"Expected catalog run ID"`
	Step  int64  `name:"step" required:"true" description:"Checkpoint timestep"`
	Dir   string `name:"dir" required:"true" description:"Checkpoint directory"`
}

var ErrConfiguration = errors.New("invalid checkpoint upload configuration")

func (c Config) Validate() error {
	u, err := url.Parse(c.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ErrConfiguration
	}
	if !web.ValidSegment(c.Run) || c.RunID <= 0 || c.Step < 0 || c.Dir == "" || strings.TrimSpace(c.Token) == "" {
		return ErrConfiguration
	}
	return nil
}
