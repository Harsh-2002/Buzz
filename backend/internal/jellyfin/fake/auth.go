package fake

import (
	"net/http"
	"strings"
	"time"
)

type publicSystemInfoDTO struct {
	ID                     string `json:"Id"`
	ServerName             string `json:"ServerName"`
	Version                string `json:"Version"`
	ProductName            string `json:"ProductName"`
	StartupWizardCompleted bool   `json:"StartupWizardCompleted"`
}

func (h *Handler) publicSystemInfo(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, publicSystemInfoDTO{
		ID:                     h.seed.Server.ID,
		ServerName:             h.seed.Server.Name,
		Version:                h.seed.Server.Version,
		ProductName:            "Jellyfin Server",
		StartupWizardCompleted: true,
	})
}

type passwordLogin struct {
	Username string `json:"Username"`
	Pw       string `json:"Pw"`
}

func (h *Handler) authenticateByName(w http.ResponseWriter, r *http.Request) {
	info, ok := requireClientInfo(r)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var body passwordLogin
	if !decodeBody(w, r, &body) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	user := h.findUserByName(body.Username)
	if user == nil || user.Password != body.Pw {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	token := h.newToken(user, info)
	writeJSON(w, http.StatusOK, h.authResult(user, token, info))
}

func (h *Handler) findUserByName(name string) *User {
	name = strings.TrimSpace(name)
	for i := range h.seed.Users {
		if strings.EqualFold(h.seed.Users[i].Name, name) {
			return &h.seed.Users[i]
		}
	}
	return nil
}

func (h *Handler) authResult(user *User, token string, info clientInfo) authResult {
	return authResult{
		User: h.userDTO(user),
		SessionInfo: sessionInfo{
			ID:                 "sess-" + randomToken(9),
			UserID:             user.UpstreamID,
			UserName:           user.Name,
			DeviceID:           info.DeviceID,
			DeviceName:         info.Device,
			Client:             info.Client,
			ApplicationVersion: info.Version,
			ServerID:           h.seed.Server.ID,
		},
		AccessToken: token,
		ServerID:    h.seed.Server.ID,
	}
}

func (h *Handler) usersMe(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, h.userDTO(user))
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	_, token, ok := h.authenticate(r)
	if !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	h.mu.Lock()
	delete(h.tokens, token)
	h.mu.Unlock()
	writeNoContent(w)
}

func (h *Handler) userViews(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	if requested := strings.TrimSpace(r.URL.Query().Get("userId")); requested != "" && requested != user.UpstreamID {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	writeJSON(w, http.StatusOK, itemsResult{
		Items:            []itemDTO{h.libraryDTO(user)},
		TotalRecordCount: 1,
		StartIndex:       0,
	})
}

func (h *Handler) quickConnectEnabledHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.quickConnectEnabled)
}

type quickConnectResult struct {
	Authenticated bool   `json:"Authenticated"`
	Secret        string `json:"Secret"`
	Code          string `json:"Code"`
	DeviceID      string `json:"DeviceId"`
	DeviceName    string `json:"DeviceName"`
	AppName       string `json:"AppName"`
	AppVersion    string `json:"AppVersion"`
	DateAdded     string `json:"DateAdded"`
}

func (h *Handler) quickConnectInitiate(w http.ResponseWriter, r *http.Request) {
	if !h.quickConnectEnabled {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	info, ok := requireClientInfo(r)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ioDiscard(r.Body)
	h.mu.Lock()
	h.cleanupFlowsLocked(h.now())
	secret := randomToken(32)
	for h.flows[secret] != nil {
		secret = randomToken(32)
	}
	code := randomCode()
	for h.flowsByCode[code] != nil {
		code = randomCode()
	}
	flow := &quickFlow{
		Secret:     secret,
		Code:       code,
		DeviceID:   info.DeviceID,
		DeviceName: info.Device,
		AppName:    info.Client,
		AppVersion: info.Version,
		Created:    h.now(),
	}
	h.flows[secret] = flow
	h.flowsByCode[code] = flow
	h.mu.Unlock()
	writeJSON(w, http.StatusOK, h.flowResult(flow))
}

func (h *Handler) quickConnectConnect(w http.ResponseWriter, r *http.Request) {
	secret := strings.TrimSpace(r.URL.Query().Get("secret"))
	if secret == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	h.cleanupFlowsLocked(h.now())
	flow := h.flows[secret]
	h.mu.Unlock()
	if flow == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, h.flowResult(flow))
}

func (h *Handler) quickConnectAuthorize(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	userID := strings.TrimSpace(r.URL.Query().Get("userId"))
	if code == "" || userID == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if userID != user.UpstreamID {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	h.mu.Lock()
	h.cleanupFlowsLocked(h.now())
	flow := h.flowsByCode[code]
	if flow != nil {
		flow.AuthorizedUserID = user.UpstreamID
	}
	h.mu.Unlock()
	if flow == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	writeNoContent(w)
}

type quickConnectExchange struct {
	Secret string `json:"Secret"`
}

func (h *Handler) authenticateWithQuickConnect(w http.ResponseWriter, r *http.Request) {
	info, ok := requireClientInfo(r)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var body quickConnectExchange
	if !decodeBody(w, r, &body) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	h.cleanupFlowsLocked(h.now())
	flow := h.flows[body.Secret]
	authorizedUserID := ""
	if flow != nil {
		authorizedUserID = flow.AuthorizedUserID
	}
	h.mu.Unlock()
	if flow == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if authorizedUserID == "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	user := h.usersByUpstream[authorizedUserID]
	if user == nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	token := h.newToken(user, info)
	writeJSON(w, http.StatusOK, h.authResult(user, token, info))
}

func (h *Handler) flowResult(flow *quickFlow) quickConnectResult {
	h.mu.Lock()
	authorized := flow.AuthorizedUserID != ""
	h.mu.Unlock()
	return quickConnectResult{
		Authenticated: authorized,
		Secret:        flow.Secret,
		Code:          flow.Code,
		DeviceID:      flow.DeviceID,
		DeviceName:    flow.DeviceName,
		AppName:       flow.AppName,
		AppVersion:    flow.AppVersion,
		DateAdded:     flow.Created.UTC().Format(time.RFC3339),
	}
}

func (h *Handler) cleanupFlowsLocked(now time.Time) {
	const lifetime = 10 * time.Minute
	for secret, flow := range h.flows {
		if now.Sub(flow.Created) > lifetime {
			delete(h.flows, secret)
			delete(h.flowsByCode, flow.Code)
		}
	}
}
