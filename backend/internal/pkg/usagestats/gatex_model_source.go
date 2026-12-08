package usagestats

// ModelSourceGatexAnyName (GateX-owned) is a model FILTER source: the requested
// name, or a call on the GateX public group served as that model. On the
// public group usage_logs.model is the standard model a catalog alias (映射)
// rewrote the call to, so filtering a standard code also finds the calls made
// through its aliases. Set only by the GateX hook on the user's own usage
// filters (handler/usage_handler.go); repository/gatex_usage_model_filter.go
// writes the predicate. It is not a grouping source: NormalizeModelSource
// reads it as ModelSourceRequested.
const ModelSourceGatexAnyName = "gatex_any_name"
