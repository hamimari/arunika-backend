package nature

// Settings are the backoffice-editable knobs (table nature_settings).
type Settings struct {
	Enabled                bool                  `json:"enabled"`
	Routes                 Routes                `json:"routes"`
	Thresholds             map[string]Thresholds `json:"thresholds"` // by provider, "default" fallback
	DailyLimit             int                   `json:"daily_limit"`
	DeviceCap              int                   `json:"device_cap"`
	PlantNetPlan           string                `json:"plantnet_plan"`
	PlantNetGuard          int64                 `json:"plantnet_guard"`
	LevelThresholds        []int                 `json:"level_thresholds"`
	RequireServerFaceCheck bool                  `json:"require_server_face_check"`
	Prices                 map[string]float64    `json:"prices"` // EUR per call, by provider
	CostAlertEUR           float64               `json:"cost_alert_eur"`
}

// DefaultSettings are used for any key missing from the table.
func DefaultSettings() Settings {
	return Settings{
		Enabled: true,
		Routes: Routes{
			RoutePlant:   {Primary: ProviderPlantNet, Fallback: ProviderBioCLIP},
			RouteInsect:  {Primary: ProviderBioCLIP},
			RouteAnimal:  {Primary: ProviderBioCLIP},
			RouteUnknown: {Primary: ProviderBioCLIP},
		},
		Thresholds:      map[string]Thresholds{"default": DefaultThresholds},
		DailyLimit:      30,
		DeviceCap:       60,
		PlantNetPlan:    "free",
		PlantNetGuard:   450,
		LevelThresholds: []int{1, 10, 20, 30, 50},
		Prices:          map[string]float64{},
		CostAlertEUR:    5,
	}
}

// ThresholdsFor returns the thresholds of a provider, else the default.
func (s Settings) ThresholdsFor(provider string) Thresholds {
	if t, ok := s.Thresholds[provider]; ok {
		return t.withDefaults()
	}
	if t, ok := s.Thresholds["default"]; ok {
		return t.withDefaults()
	}
	return DefaultThresholds
}
