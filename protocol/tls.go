package protocol

import "crypto/tls"

// ClientTLS is the only TLS an engine speaks: TLS 1.3 with the hybrid
// post-quantum key exchange X25519MLKEM768 and nothing else, so a
// connection that can't do post-quantum key exchange doesn't happen.
func ClientTLS(serverName string) *tls.Config {
	return &tls.Config{
		ServerName:       serverName,
		MinVersion:       tls.VersionTLS13,
		CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
	}
}
