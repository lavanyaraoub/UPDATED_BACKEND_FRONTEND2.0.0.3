package settings

import (
	"EtherCAT/helper"

	"github.com/spf13/viper"
)

// EnvironmentSettings holds the environment settings of the application
type EnvironmentSettings struct {
	Version        string
	Mode           string
	ReleaseChannel string
	LogLevel       string
	UIVer          string
	HotSpotOnStart bool
	TunnelAccess   string
	DeviceID       string
	GDriveFolderID string
	// GPIOInputsEnabled starts the GPIO button handler (jog on GPIO 17,
	// zero reference on 22, program start on 23). false on machines without
	// these buttons: unconnected inputs are then not read at all.
	GPIOInputsEnabled bool
}

var envSettings = EnvironmentSettings{}
var envSettingsLoaded = false

// GetEnvSettings return a struct contains the environment settings of the system.
// Caches after first successful load. Call ResetEnvSettings() to force a re-read
// (e.g. after envconfig.yaml is updated at runtime).
func GetEnvSettings() EnvironmentSettings {
	if !envSettingsLoaded {
		viper.SetConfigType("yaml")
		viper.SetConfigName("envconfig")
		viper.AddConfigPath(helper.AppendWDPath("/configs"))
		viper.ReadInConfig()
		envSettings.Version = viper.GetString("version")
		envSettings.Mode = viper.GetString("mode")
		envSettings.ReleaseChannel = viper.GetString("rel_channel")
		envSettings.LogLevel = viper.GetString("log_level")
		envSettings.UIVer = viper.GetString("ui")
		envSettings.HotSpotOnStart = viper.GetBool("hot_spot_on_startup")
		envSettings.TunnelAccess = viper.GetString("tunnel_access")
		//new code for loggs and google drive.
		envSettings.DeviceID = viper.GetString("device_id")
		envSettings.GDriveFolderID = viper.GetString("gdrive_folder_id")
		// Missing key = true, so machines with an older envconfig.yaml keep
		// their GPIO buttons working.
		viper.SetDefault("gpio_inputs_enabled", true)
		envSettings.GPIOInputsEnabled = viper.GetBool("gpio_inputs_enabled")
		envSettingsLoaded = true
	}
	return envSettings
}

// ResetEnvSettings clears the cached env settings so the next call to
// GetEnvSettings re-reads envconfig.yaml from disk. Use this after
// updating the config file at runtime.
func ResetEnvSettings() {
	envSettings = EnvironmentSettings{}
	envSettingsLoaded = false
}

// //GetEnvConfig read the environment config
// func GetEnvConfig(key string) string {
// 	viper.SetConfigType("yaml")
// 	viper.SetConfigName("envconfig")
// 	viper.AddConfigPath("./configs")
// 	viper.ReadInConfig()
// 	return viper.GetString(key)
// }
