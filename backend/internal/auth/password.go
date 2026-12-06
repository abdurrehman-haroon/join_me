package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// argon2id settings recommended by OWASP (19 MiB, 2 passes, 1 lane). Each hash
// stores its own settings, so these can be raised later without breaking old ones.
const (
	argonMemoryKiB = 19 * 1024
	argonPasses    = 2
	argonLanes     = 1
	argonKeyLength = 32
)

// Each argon2id run uses 19 MiB, so only a few run at once; the rest wait their turn.
// This keeps a flood of sign-in requests from exhausting the server's memory.
var argonSlots = make(chan struct{}, 4)

// hashPassword returns the password's argon2id hash in the standard PHC string form,
// e.g. "$argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>".
func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	argonSlots <- struct{}{}
	key := argon2.IDKey([]byte(password), salt, argonPasses, argonMemoryKiB, argonLanes, argonKeyLength)
	<-argonSlots
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemoryKiB, argonPasses, argonLanes,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// passwordMatches checks a password against a hash made by hashPassword.
func passwordMatches(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	var memory, passes uint32
	var lanes uint8
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &passes, &lanes); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false
	}
	argonSlots <- struct{}{}
	got := argon2.IDKey([]byte(password), salt, passes, memory, lanes, uint32(len(want)))
	<-argonSlots
	return subtle.ConstantTimeCompare(got, want) == 1
}

// dummyPasswordHash is checked when an email has no password, so a wrong email takes as
// long to reject as a wrong password and response times do not reveal who has an account.
var dummyPasswordHash, _ = hashPassword("not a real password")

// Wrong passwords allowed per email in a window before sign-in pauses for that email.
// Kept in memory, so each API instance counts separately and a restart forgets.
const (
	maxFailedLogins    = 10
	failedLoginsWindow = 15 * time.Minute
)

var failedLogins = &loginFailures{byEmail: map[string]loginFailure{}}

type loginFailure struct {
	count int
	since time.Time
}

type loginFailures struct {
	mu      sync.Mutex
	byEmail map[string]loginFailure
}

func (failures *loginFailures) blocked(email string) bool {
	failures.mu.Lock()
	defer failures.mu.Unlock()
	failure := failures.byEmail[email]
	return failure.count >= maxFailedLogins && time.Since(failure.since) < failedLoginsWindow
}

func (failures *loginFailures) record(email string) {
	failures.mu.Lock()
	defer failures.mu.Unlock()
	// Forget windows that have ended, so the map cannot grow without bound.
	if len(failures.byEmail) > 10000 {
		for key, failure := range failures.byEmail {
			if time.Since(failure.since) >= failedLoginsWindow {
				delete(failures.byEmail, key)
			}
		}
	}
	failure := failures.byEmail[email]
	if time.Since(failure.since) >= failedLoginsWindow {
		failure = loginFailure{since: time.Now()}
	}
	failure.count++
	failures.byEmail[email] = failure
}

func (failures *loginFailures) clear(email string) {
	failures.mu.Lock()
	defer failures.mu.Unlock()
	delete(failures.byEmail, email)
}
