package main

import "strconv"

// digestStep is the Delivery.Step of the digest; the steps count from 1.
const digestStep = 0

// stepName names a Delivery.Step in a takedown reference.
func stepName(step int) string {
	if step == digestStep {
		return "digest"
	}
	return strconv.Itoa(step)
}
