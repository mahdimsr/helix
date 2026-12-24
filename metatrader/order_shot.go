package metatrader

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"
)

type orderShotBuffer struct {
	data []byte
	size int
}

func (b *orderShotBuffer) receive(line string) {
	var part struct {
		Offset, Size   int
		Caption, Chunk string
	}
	if json.Unmarshal([]byte(line), &part) != nil || part.Size <= 0 || part.Size > 8000000 {
		log.Print("SHOT invalid packet")
		return
	}
	if part.Offset == 0 {
		b.data = make([]byte, 0, part.Size)
		b.size = part.Size
	}
	if part.Offset != len(b.data) || part.Size != b.size || len(part.Chunk) > b.size-len(b.data) {
		*b = orderShotBuffer{}
		log.Print("SHOT incomplete or out-of-order transfer")
		return
	}
	b.data = append(b.data, part.Chunk...)
	if len(b.data) != b.size {
		return
	}
	encoded := b.data
	*b = orderShotBuffer{}
	go func() {
		if err := uploadOrderShot(encoded, part.Caption); err != nil {
			log.Printf("SHOT %s: %v", part.Caption, err)
			return
		}
		log.Printf("SHOT delivered: %s", part.Caption)
	}()
}

func uploadOrderShot(encoded []byte, caption string) error {
	token := strings.TrimSpace(os.Getenv("TELEGRAM_API_KEY"))
	chat := strings.TrimSpace(os.Getenv("TELEGRAM_CHAT_ID"))
	if token == "" || chat == "" {
		return fmt.Errorf("missing TELEGRAM_API_KEY or TELEGRAM_CHAT_ID")
	}
	photo := make([]byte, base64.StdEncoding.DecodedLen(len(encoded)))
	n, err := base64.StdEncoding.Decode(photo, encoded)
	if err != nil {
		return err
	}
	photo = photo[:n]
	if _, err := png.DecodeConfig(bytes.NewReader(photo)); err != nil {
		return fmt.Errorf("invalid PNG: %w", err)
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err := w.WriteField("chat_id", chat); err != nil {
		return err
	}
	if err := w.WriteField("caption", caption); err != nil {
		return err
	}
	file, err := w.CreateFormFile("photo", "order.png")
	if err != nil {
		return err
	}
	if _, err := file.Write(photo); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	client := http.Client{Timeout: 30 * time.Second}
	res, err := client.Post("https://api.telegram.org/bot"+token+"/sendPhoto", w.FormDataContentType(), &body)
	if err != nil {
		return fmt.Errorf("Telegram network error: %s", strings.ReplaceAll(err.Error(), token, "[redacted]"))
	}
	defer res.Body.Close()
	var reply struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&reply); err != nil {
		return fmt.Errorf("Telegram HTTP %d: %w", res.StatusCode, err)
	}
	if res.StatusCode != http.StatusOK || !reply.OK {
		return fmt.Errorf("Telegram HTTP %d: %s", res.StatusCode, reply.Description)
	}
	return nil
}
