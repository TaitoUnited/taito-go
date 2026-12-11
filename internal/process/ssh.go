package process

// SSHOptions are the options of every ssh that Taito runs itself, such as
// the tunnel of a database or the copy of a secret to a server. Taito runs
// ssh without a question to the user: BatchMode makes it fail instead of
// asking for a passphrase, a password or the confirmation of an unknown
// host key, while keys, the agent and the SSH config still work. Host keys
// are checked as always. ConnectTimeout makes an unreachable server fail
// instead of hanging.
var SSHOptions = []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=15"}
