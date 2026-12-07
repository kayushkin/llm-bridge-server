package api

import "net/http"

// Switch is a stored server setting that turns a feature on: support duty
// and routing, or contractual SLA.
type Switch struct {
	// Enabled is read at each request, so a change takes effect at once.
	Enabled func() bool
	// SettingName is what an administrator turns on, named in the refusal.
	SettingName string
}

func (s Switch) checked(setter string) *Switch {
	if s.Enabled == nil {
		panic("issues: " + setter + " needs Enabled; leave it uncalled to keep the feature off")
	}
	return &s
}

// SetSupportRouting gives the API the server's switch for support duty and
// routing. Until it is called they are off.
func (a *API) SetSupportRouting(supportRouting Switch) {
	a.supportRouting = supportRouting.checked("SetSupportRouting")
}

// SetSLA gives the API the server's switch for contractual SLA. Until it is
// called the SLA routes answer 503.
func (a *API) SetSLA(sla Switch) { a.sla = sla.checked("SetSLA") }

// on reports whether the switch is on. A switch the server never set is off.
func (s *Switch) on() bool { return s != nil && s.Enabled() }

// answeredOff answers 503 with code, and reports true, while the switch is
// off.
func (s *Switch) answeredOff(w http.ResponseWriter, code, off string) bool {
	if s.on() {
		return false
	}
	if s != nil {
		off += "; an administrator turns on " + s.SettingName
	}
	writeCoded(w, http.StatusServiceUnavailable, code, off)
	return true
}

func (a *API) requiringSupportRouting(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.supportRouting.answeredOff(w, "support_routing_off", "support duty and routing are off on this server") {
			next(w, r)
		}
	}
}

func (a *API) requiringSLA(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.sla.answeredOff(w, "sla_off", "contractual SLA is off on this server") {
			next(w, r)
		}
	}
}
