package sysproxy

import "sync"

// Controller manages system proxy enable/disable state safely.
type Controller struct {
	mu       sync.Mutex
	enabled  bool
	endpoint Endpoint
}

// NewController constructs a system proxy Controller.
func NewController() *Controller {
	return &Controller{}
}

// Enable sets the OS system proxy to ep.
func (c *Controller) Enable(ep Endpoint) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := applySystemProxy(true, ep); err != nil {
		return err
	}
	c.enabled = true
	c.endpoint = ep
	return nil
}

// Disable turns off the OS system proxy if previously enabled (or resets it).
func (c *Controller) Disable() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.enabled {
		return nil
	}
	err := applySystemProxy(false, c.endpoint)
	c.enabled = false
	return err
}

// Status returns whether the system proxy is enabled and its active endpoint.
func (c *Controller) Status() (bool, Endpoint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enabled, c.endpoint
}
