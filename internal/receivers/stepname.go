package receivers

import "strconv"

// DigestStep is the Delivery.Step of the digest; the steps count from 1.
const DigestStep = 0

// StepName names a Delivery.Step in a takedown reference.
func StepName(step int) string {
	if step == DigestStep {
		return "digest"
	}
	return strconv.Itoa(step)
}
