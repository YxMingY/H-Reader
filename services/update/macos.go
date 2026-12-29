package update

import "errors"

// StartMacUpdate uses only the offer selected by Check. Sparkle's delegate
// restricts the appcast to this exact build, channel, size and archive URL.
func (s *Service) StartMacUpdate(build int) error {
	t := &s.transfer
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.offer
	if build <= 0 || r.Build != build || r.Download == "" {
		return invalid
	}
	return startMac(r)
}

func (s *Service) MacUpdateState() string { return macState() }

func (s *Service) ResumeMacUpdate() error {
	if macState() != "ready" || s.beforeQuit == nil {
		return errors.New("没有等待重启的更新。")
	}
	if err := s.beforeQuit(); err != nil {
		return err
	}
	return resumeMac()
}
