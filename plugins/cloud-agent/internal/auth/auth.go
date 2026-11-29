package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"golang.org/x/crypto/bcrypt"
	"gpuworks.ai/cloud-agent/internal/store"
	"net/http"
	"strings"
	"sync"
	"time"
)

const CookieName = "cloud_agent_session"

func ID() string {
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func Hash(token string) string { h := sha256.Sum256([]byte(token)); return hex.EncodeToString(h[:]) }

type Service struct {
	Store  *store.Store
	Secure bool
	mu     sync.RWMutex
}

func (s *Service) Register(r *http.Request, email, password string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if len(password) < 8 || len(password) > 72 || !strings.Contains(email, "@") || len(email) > 254 {
		return errors.New("valid email and password of 8–72 characters required")
	}
	h, e := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if e != nil {
		return e
	}
	return s.Store.CreateUser(r.Context(), store.User{ID: ID(), Email: email, PasswordHash: h})
}
func (s *Service) Login(w http.ResponseWriter, r *http.Request, email, password string) error {
	u, e := s.Store.User(r.Context(), strings.ToLower(strings.TrimSpace(email)))
	if e != nil || u.Disabled || bcrypt.CompareHashAndPassword(u.PasswordHash, []byte(password)) != nil {
		return errors.New("invalid credentials")
	}
	token := ID()
	expires := time.Now().Add(7 * 24 * time.Hour)
	if e = s.Store.NewSession(r.Context(), Hash(token), u.ID, expires.Unix()); e != nil {
		return e
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: token, Path: "/", HttpOnly: true, Secure: s.cookieSecure(), SameSite: http.SameSiteStrictMode, Expires: expires})
	return nil
}
func (s *Service) User(r *http.Request) (store.User, error) {
	c, e := r.Cookie(CookieName)
	if e != nil {
		return store.User{}, e
	}
	return s.Store.Session(r.Context(), Hash(c.Value))
}
func (s *Service) Logout(w http.ResponseWriter, r *http.Request) error {
	c, e := r.Cookie(CookieName)
	if e == nil {
		e = s.Store.Logout(r.Context(), Hash(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.cookieSecure(), SameSite: http.SameSiteStrictMode})
	return e
}

func (s *Service) SetSecure(value bool) { s.mu.Lock(); defer s.mu.Unlock(); s.Secure = value }
func (s *Service) cookieSecure() bool   { s.mu.RLock(); defer s.mu.RUnlock(); return s.Secure }
