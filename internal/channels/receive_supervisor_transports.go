package channels

import "strings"

// These options bind dynamically resolved tokens to the same immutable actual
// factory used by report delivery and HTTP tests. Nil retains source defaults.
func (s *ChannelSupervisor) telegramReceiveOptions(token string, h Health) TelegramReceiveOptions {
	o := s.o.Telegram
	o.Admission = s.o.Admission
	o.Health = h
	if f := s.o.Transports; f != nil {
		o.Adapter = f.Telegram(token)
		if o.Base == "" {
			o.Base = f.o.TelegramAPIBase
		}
		if o.HTTP == nil {
			o.HTTP = f.normal
		}
	}
	return o
}
func (s *ChannelSupervisor) slackReceiveOptions(token string, h Health) SlackReceiveOptions {
	o := s.o.Slack
	o.Admission = s.o.Admission
	o.Health = h
	if f := s.o.Transports; f != nil {
		o.Adapter = f.Slack(token)
		if o.APIBase == "" {
			o.APIBase = f.o.SlackAPIBase
		}
		if o.HTTP == nil {
			o.HTTP = f.normal
		}
		if o.Download == nil {
			o.Download = f.upload
		}
	}
	return o
}

// DirectoryClient borrows the same source HTTP pool and endpoint. Production
// retains its process-wide token cache; trusted fixture endpoints stay scoped.
func (f *Transports) DirectoryClient() *SlackDirectoryClient {
	if !f.Ready() {
		return nil
	}
	o := SlackDirectoryOptions{HTTP: f.normal}
	if strings.TrimRight(f.o.SlackAPIBase, "/") != "https://slack.com/api" {
		o.Base = f.o.SlackAPIBase
	}
	c := NewSlackDirectoryClient(o)
	c.http = f.normal
	return c
}
