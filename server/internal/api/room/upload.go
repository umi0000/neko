package room

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/m1k1o/neko/server/pkg/utils"
)

// maximum upload size of 32 MB
const multipartFormMaxMemory = 32 << 20

// how long uploaded files are kept after they were handed over to the browser
var uploadDirTTL = 1 * time.Hour

// removeUploadDir removes uploaded files right away, or after uploadDirTTL if they
// were handed over to the browser, because it may read them only later (e.g. when
// a form with a picked file is submitted).
func removeUploadDir(dir string, handedOver bool) {
	if handedOver {
		time.AfterFunc(uploadDirTTL, func() { removeUploadDir(dir, false) })
		return
	}

	if err := os.RemoveAll(dir); err != nil {
		log.Err(err).Str("dir", dir).Msg("unable to remove upload directory")
	}
}

// Reserve the original names before picking suffixes so a duplicate cannot steal
// the original name of another file in the same request.
func stageUploadedFiles(dir string, uploads []*multipart.FileHeader) ([]string, error) {
	names := make(map[string]int, len(uploads))
	for _, upload := range uploads {
		name := upload.Filename
		if name == "" || name == "." || name == ".." || name == "/" || path.Base(name) != name {
			return nil, errors.New("invalid uploaded file name")
		}
		names[name] = 0
	}

	files := make([]string, 0, len(uploads))
	for _, upload := range uploads {
		original := upload.Filename
		name := original
		if names[original] == 0 {
			names[original] = 1
		} else {
			ext := path.Ext(original)
			if ext == original {
				ext = ""
			}
			stem := strings.TrimSuffix(original, ext)
			for i := names[original]; ; i++ {
				candidate := fmt.Sprintf("%s (%d)%s", stem, i, ext)
				if _, taken := names[candidate]; !taken {
					name = candidate
					names[name] = 1
					names[original] = i + 1
					break
				}
			}
		}

		filename := path.Join(dir, name)
		if err := writeUploadedFile(filename, upload); err != nil {
			return nil, err
		}
		files = append(files, filename)
	}
	return files, nil
}

func writeUploadedFile(filename string, upload *multipart.FileHeader) error {
	src, err := upload.Open()
	if err != nil {
		return fmt.Errorf("open uploaded file: %w", err)
	}
	defer src.Close()

	dst, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("create staged file: %w", err)
	}
	_, copyErr := io.Copy(dst, src)
	return errors.Join(copyErr, dst.Close())
}

func (h *RoomHandler) uploadDrop(w http.ResponseWriter, r *http.Request) error {
	if !h.desktop.IsUploadDropEnabled() {
		return utils.HttpBadRequest("upload drop is disabled")
	}

	err := r.ParseMultipartForm(multipartFormMaxMemory)
	if err != nil {
		return utils.HttpBadRequest("failed to parse multipart form").WithInternalErr(err)
	}

	//nolint
	defer r.MultipartForm.RemoveAll()

	X, err := strconv.Atoi(r.FormValue("x"))
	if err != nil {
		return utils.HttpBadRequest("no X coordinate received").WithInternalErr(err)
	}

	Y, err := strconv.Atoi(r.FormValue("y"))
	if err != nil {
		return utils.HttpBadRequest("no Y coordinate received").WithInternalErr(err)
	}

	req_files := r.MultipartForm.File["files"]
	if len(req_files) == 0 {
		return utils.HttpBadRequest("no files received")
	}

	dir, err := os.MkdirTemp("", "neko-drop-*")
	if err != nil {
		return utils.HttpInternalServerError().
			WithInternalErr(err).
			WithInternalMsg("unable to create temporary directory")
	}

	handedOver := false
	defer func() { removeUploadDir(dir, handedOver) }()

	files, err := stageUploadedFiles(dir, req_files)
	if err != nil {
		return utils.HttpInternalServerError().WithInternalErr(err).WithInternalMsg("unable to stage uploaded files")
	}

	if !h.desktop.DropFiles(X, Y, files) {
		return utils.HttpInternalServerError().
			WithInternalMsg("unable to drop files")
	}

	handedOver = true

	return utils.HttpSuccess(w)
}

func (h *RoomHandler) uploadDialogPost(w http.ResponseWriter, r *http.Request) error {
	if !h.desktop.IsFileChooserDialogEnabled() {
		return utils.HttpBadRequest("file chooser dialog is disabled")
	}

	err := r.ParseMultipartForm(multipartFormMaxMemory)
	if err != nil {
		return utils.HttpBadRequest("failed to parse multipart form").WithInternalErr(err)
	}

	//nolint
	defer r.MultipartForm.RemoveAll()

	req_files := r.MultipartForm.File["files"]
	if len(req_files) == 0 {
		return utils.HttpBadRequest("no files received")
	}

	if !h.desktop.IsFileChooserDialogOpened() {
		return utils.HttpUnprocessableEntity("file chooser dialog is not open")
	}

	dir, err := os.MkdirTemp("", "neko-dialog-*")
	if err != nil {
		return utils.HttpInternalServerError().
			WithInternalErr(err).
			WithInternalMsg("unable to create temporary directory")
	}

	handedOver := false
	defer func() { removeUploadDir(dir, handedOver) }()

	if _, err := stageUploadedFiles(dir, req_files); err != nil {
		return utils.HttpInternalServerError().WithInternalErr(err).WithInternalMsg("unable to stage uploaded files")
	}

	if err := h.desktop.HandleFileChooserDialog(dir); err != nil {
		return utils.HttpInternalServerError().
			WithInternalErr(err).
			WithInternalMsg("unable to handle file chooser dialog")
	}

	handedOver = true

	return utils.HttpSuccess(w)
}

func (h *RoomHandler) uploadDialogClose(w http.ResponseWriter, r *http.Request) error {
	if !h.desktop.IsFileChooserDialogEnabled() {
		return utils.HttpBadRequest("file chooser dialog is disabled")
	}

	if !h.desktop.IsFileChooserDialogOpened() {
		return utils.HttpUnprocessableEntity("file chooser dialog is not open")
	}

	h.desktop.CloseFileChooserDialog()

	return utils.HttpSuccess(w)
}
