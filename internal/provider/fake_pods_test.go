package provider

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

// Handles GET /pods/{id}, which reads the identifier as a pod_id first and then as a client_id, as the API does.
func (f *fakeAPI) handlePod(w http.ResponseWriter, r *http.Request, path string) bool {
	if path == "/pods" && r.Method == http.MethodPost {
		var pod client.Pod
		_ = json.NewDecoder(r.Body).Decode(&pod)
		if existing := f.pods[tenantPodID]; existing != nil {
			writeJSON(w, 200, existing)
			return true
		}
		pod.PodID = tenantPodID
		f.pods[tenantPodID] = &pod
		writeJSON(w, 201, pod)
		return true
	}
	id, ok := strings.CutPrefix(path, "/pods/")
	if ok && r.Method == http.MethodDelete {
		delete(f.pods, id)
		w.WriteHeader(204)
		return true
	}
	if !ok || strings.Contains(id, "/") || r.Method != http.MethodGet {
		return false
	}
	if pod, found := f.pods[id]; found {
		writeJSON(w, http.StatusOK, pod)
		return true
	}
	for _, pod := range f.pods {
		if pod.ClientID != "" && pod.ClientID == id {
			writeJSON(w, http.StatusOK, pod)
			return true
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"name": "NotFoundError", "message": "Pod not found"})
	return true
}

func (f *fakeAPI) addPod(pod client.Pod) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pods[pod.PodID] = &pod
}
