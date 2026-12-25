// Package orders demonstrates HTTP discovery without a running server.
package orders

import (
	"encoding/json"
	"net/http"

	commerce "github.com/chowyu12/logicmap/sample"
)

type API struct{ Services commerce.Services }

func Routes(mux *http.ServeMux, api *API) {
	mux.HandleFunc("POST /orders", api.Submit)
}

func (api *API) Submit(w http.ResponseWriter, r *http.Request) {
	result := commerce.CreateOrder(api.Services)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"result": result})
}
