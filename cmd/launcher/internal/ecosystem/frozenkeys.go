package ecosystem

// CargoRouteRegistriesKey is the one key (besides "path") a
// [routes.ecosystems.cargo] block may carry. It stays here so registryroutes'
// routes-file parser can name it without importing a Strategy (ADR 0048).
const CargoRouteRegistriesKey = "registries"
