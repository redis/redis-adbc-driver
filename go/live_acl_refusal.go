// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "strings"

// liveFCALLRefused reports that err is Redis's own ACL refusal of a live
// write's FCALL, which proves that the function never started and so wrote
// nothing.
//
// Redis checks a command's ACL before it runs it: for FCALL, the command
// permission and read and write access to every declared key. A refusal there
// is a direct NOPERM reply in one of the exact forms below. An ACL failure
// inside a function body, after earlier calls in it may have written, is an
// ERR "ACL failure in script: ... script: <function>, on @user_function:<line>."
// reply instead (verified on Redis 8.8), and a NOPERM error_reply a driver
// function returns has its own text; neither matches. Only the direct native
// reply decides: an error that wraps or joins it can also hold reply loss.
func liveFCALLRefused(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	msg := native.Error()
	return msg == "NOPERM No permissions to access a key" ||
		msg == "NOPERM this user has no permissions to run the 'fcall' command" ||
		strings.HasPrefix(msg, "NOPERM User ") && strings.HasSuffix(msg, " has no permissions to run the 'fcall' command")
}

// liveRefused is err, a refusal liveFCALLRefused proved, as a definite
// insufficient_privilege error (SQLSTATE 42501, ADBC UNAUTHORIZED).
func liveRefused(err error, context string) error {
	return stateErrorf(statePermissionDenied, "%s: %s", context, err.Error())
}
