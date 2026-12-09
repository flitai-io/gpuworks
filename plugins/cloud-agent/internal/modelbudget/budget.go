// Package modelbudget bounds Agent generation without changing deployment facts.
package modelbudget

// Output reserves working room for tool history on smaller deployed windows.
// Zero means the deployment did not supply usable limits, never unlimited.
func Output(contextWindow, deploymentMaximum int) int {
	if contextWindow <= 0 || deploymentMaximum <= 0 {
		return 0
	}
	budget := min(contextWindow, deploymentMaximum)
	if contextWindow <= 16384 && budget > 2048 {
		budget = 2048
	}
	return budget
}
