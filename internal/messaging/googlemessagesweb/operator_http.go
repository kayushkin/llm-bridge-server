package googlemessagesweb

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// OperatorAPI is what the operator's own pages and the health check ask of the
// bridge. The server mounts it under /messaging/, beside multichat's routes for
// the same rooms, and decides who may call it.
type OperatorAPI struct {
	Bridge   *Bridge
	activity *extensionActivity
}

// Register mounts the operator's routes.
func (a *OperatorAPI) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /conversations/{room_id}/image-saving", a.readImageSaving)
	mux.HandleFunc("PUT /conversations/{room_id}/image-saving", a.chooseImageSaving)
	mux.HandleFunc("PUT /google-messages/image-saving-settings", a.chooseSaveImagesByDefault)
	mux.HandleFunc("POST /google-messages/withheld-images/{withheld_image_id}/approve", a.approveWithheldImage)
	mux.HandleFunc("GET /google-messages/extension-health", a.answerExtensionHealth)
}

func statusOfImageSavingError(err error) int {
	switch {
	case errors.Is(err, ErrNotAGoogleMessagesRoom), errors.Is(err, ErrNoSuchWithheldImage):
		return http.StatusNotFound
	case errors.Is(err, ErrImageNotApproved):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

func (a *OperatorAPI) readImageSaving(w http.ResponseWriter, r *http.Request) {
	saving, err := a.Bridge.ImageSavingOfRoom(r.PathValue("room_id"))
	if err != nil {
		writeError(w, statusOfImageSavingError(err), err)
		return
	}
	writeJSON(w, http.StatusOK, saving)
}

func (a *OperatorAPI) chooseImageSaving(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Choice ImageSavingChoice `json:"choice"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if !slices.Contains(ImageSavingChoices, request.Choice) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("choice must be one of %q", ImageSavingChoices))
		return
	}
	if err := a.Bridge.ChooseImageSaving(r.PathValue("room_id"), request.Choice); err != nil {
		writeError(w, statusOfImageSavingError(err), err)
		return
	}
	a.readImageSaving(w, r)
}

func (a *OperatorAPI) chooseSaveImagesByDefault(w http.ResponseWriter, r *http.Request) {
	var request struct {
		SaveImagesByDefault *bool `json:"save_images_by_default"`
	}
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if request.SaveImagesByDefault == nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("save_images_by_default is required"))
		return
	}
	if err := a.Bridge.ChooseSaveImagesByDefault(*request.SaveImagesByDefault); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"save_images_by_default": *request.SaveImagesByDefault})
}

func (a *OperatorAPI) approveWithheldImage(w http.ResponseWriter, r *http.Request) {
	withheldImageID, err := strconv.ParseInt(r.PathValue("withheld_image_id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("withheld_image_id: %w", err))
		return
	}
	image, err := a.Bridge.ApproveWithheldImage(withheldImageID)
	if err != nil {
		writeError(w, statusOfImageSavingError(err), err)
		return
	}
	writeJSON(w, http.StatusOK, image)
}

func (a *OperatorAPI) answerExtensionHealth(w http.ResponseWriter, r *http.Request) {
	if problem := a.activity.problem(time.Now()); problem != "" {
		// Not writeError: the health check asks every minute, and a log line
		// for each would bury the ones that say something new.
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": problem})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
