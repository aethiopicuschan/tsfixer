package ts

// CCResult is the exported form of ccResult for tests.
type CCResult = ccResult

// Results of Classifier.Classify.
const (
	CCOK        = ccOK
	CCDuplicate = ccDuplicate
	CCLoss      = ccLoss
)

// Classifier exposes the continuity counter state machine to tests.
type Classifier struct {
	state ccState
}

// Classify feeds one packet header to the state machine.
func (c *Classifier) Classify(p Packet, identical bool, verified bool) (result CCResult, lost int) {
	result, lost = c.state.classify(&p, identical, verified)
	return
}
