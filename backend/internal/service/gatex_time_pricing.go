package service

// GatexValidateTimePricing (GateX-owned) exposes upstream's time pricing check to the GateX
// catalog, which writes channel pricing with periods (DeepSeek's peak hours)
// and refuses at draft time what the channel update would refuse at
// publication. nil or no periods = none, valid.
func GatexValidateTimePricing(config *ChannelTimePricing) error {
	return validateChannelTimePricing(config)
}
