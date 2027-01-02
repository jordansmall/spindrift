package main

import "spindrift.dev/sdk/driver"

// TransientPatterns is opencode's ordered marker list. The numeric status
// markers are phrase-anchored so a digit run such as a token count does not
// match, and the 429 markers come first to beat "Overloaded".
var TransientPatterns = []driver.Pattern{
	{Substr: "rate_limit_error", Reason: driver.RateLimit},
	{Substr: "status 429", Reason: driver.RateLimit},
	{Substr: "status code 429", Reason: driver.RateLimit},
	{Substr: "429 Too Many Requests", Reason: driver.RateLimit},
	{Substr: `"statusCode":429`, Reason: driver.RateLimit},
	{Substr: "overloaded_error", Reason: driver.Overloaded},
	{Substr: "status 529", Reason: driver.Overloaded},
	{Substr: "status code 529", Reason: driver.Overloaded},
	{Substr: `"statusCode":529`, Reason: driver.Overloaded},
	{Substr: "Overloaded", Reason: driver.Overloaded},
}

// TerminalPatterns holds markers for non-retryable argv rejections. opencode
// answers an unknown flag with the `run` usage dump instead of yargs' "Unknown
// argument" line; that marker guards an opencode that stops swallowing it.
var TerminalPatterns = []driver.Pattern{
	{Substr: "opencode run [message..]", Reason: driver.UnsupportedFlag},
	{Substr: "Unknown argument", Reason: driver.UnsupportedFlag},
}
