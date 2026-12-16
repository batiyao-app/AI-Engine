package engine

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/batiyao-app/AI-Engine/protocol"
)

// CodeUnsignedBuild is Batiyao refusing a build it didn't sign.
const CodeUnsignedBuild = "UNSIGNED_BUILD"

// UnsignedRetry is how long a refused build waits before trying again (a
// new release is accepted once Batiyao has signed it).
var UnsignedRetry = 5 * time.Minute

// Refused is Batiyao declining the hello.
type Refused struct{ Code, Message string }

func (r *Refused) Error() string {
	if r.Code == CodeUnsignedBuild {
		return "this build isn't one Batiyao signed; run batiyao-engine update"
	}
	if r.Message != "" {
		return fmt.Sprintf("Batiyao refused the connection: %s (%s)", r.Message, r.Code)
	}
	return "Batiyao refused the connection: " + r.Code
}

func refusal(f protocol.Frame) error {
	var e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(f.Error, &e)
	if e.Code == "" && e.Message == "" {
		return fmt.Errorf("not welcomed: %s", f.Type)
	}
	return &Refused{Code: e.Code, Message: e.Message}
}
