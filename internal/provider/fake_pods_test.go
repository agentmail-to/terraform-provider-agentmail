package provider

import (
	"net/http"
	"strings"

	"github.com/agentmail-to/terraform-provider-agentmail/internal/client"
)

// Handles GET /pods/{id}, which reads the identifier as a pod_id first and then as a client_id, as the API does.
func (f *fakeAPI) handlePod(w http.ResponseWriter, r *http.Request, path string) bool {
	id, ok := strings.CutPrefix(path, "/pods/")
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
