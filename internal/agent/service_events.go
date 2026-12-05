package agent

import ()

func (s *Service) sinkMap() map[string]func(threadID, method string, params map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sinks == nil {
		s.sinks = map[string]func(threadID, method string, params map[string]any){}
	}
	return s.sinks
}

func (s *Service) Subscribe(connID string, fn func(threadID, method string, params map[string]any)) {
	s.sinkMap()[connID] = fn
}

func (s *Service) Unsubscribe(connID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sinks, connID)
}

// Broadcast fans an agent event out to every subscribed gateway connection.
func (s *Service) Broadcast(threadID, method string, params map[string]any) {
	s.mu.Lock()
	sinks := make([]func(string, string, map[string]any), 0, len(s.sinks))
	for _, fn := range s.sinks {
		sinks = append(sinks, fn)
	}
	s.mu.Unlock()
	for _, fn := range sinks {
		fn(threadID, method, params)
	}
}
