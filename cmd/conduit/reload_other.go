//go:build !unix

package main

import "context"

func listenReload(context.Context, func(context.Context) error) {}
