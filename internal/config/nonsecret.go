package config

import "strings"

// nonSecret is every text setting that is neither a secret nor a path: the
// views show it as it is. Each is named by the type that declares it and its
// name, as in `receivers.WebHookReceiver.Method`. A text setting is decided by a
// secret:"true" or path:"true" tag instead, or by being here; the views hide one
// that is none of them, and TestEveryStringFieldDecided fails until it is
// decided.
var nonSecret = lines(`
	annotators.ADSBExchangeAnnotator.ReferenceGeolocation
	annotators.ADSBExchangeAnnotator.SelectedFields
	annotators.ADSBProvider.APIKeyHeader
	annotators.ADSBProvider.Name
	annotators.ADSBProvider.PublicURL
	annotators.ADSBProvidersAnnotator.ReferenceGeolocation
	annotators.ADSBProvidersAnnotator.SelectedFields
	annotators.ADSBdbAnnotator.SelectedFields
	annotators.AircraftDBAnnotator.SelectedFields
	annotators.AirframesAnnotator.SelectedFields
	annotators.AirlineAnnotator.Codes
	annotators.AirlineAnnotator.SelectedFields
	annotators.AirportsAnnotator.SelectedFields
	annotators.FAAAnnotator.SelectedFields
	annotators.GroundStationAnnotator.SelectedFields
	annotators.LLMAnnotator.SelectedFields
	annotators.LabelAnnotator.Descriptions
	annotators.LabelAnnotator.SelectedFields
	annotators.Tar1090Annotator.PublicURL
	annotators.Tar1090Annotator.ReferenceGeolocation
	annotators.Tar1090Annotator.SelectedFields
	annotators.WatchlistAnnotator.SelectedFields
	annotators.WeatherAnnotator.SelectedFields
	config.DigestConfig.Schedule
	config.DigestConfig.Time
	config.DigestConfig.Weekday
	core.ACARSConnectionConfig.SelectedFields
	core.ACARSJSONConnection.Host
	core.ACARSJSONConnection.Transport
	core.ACARSProcessorDatabaseConfig.Type
	core.ACARSProcessorSettings.AllowedPrivateAddresses
	core.ACARSProcessorSettings.LogFormat
	core.ACARSProcessorSettings.LogLevel
	core.ACARSProcessorSettings.Timezone
	core.AdditionalConnectionConfig.Tag
	core.HTTPServerConfig.Address
	core.IntakeConfig.DropLabels
	core.LLMAWS.ExternalID
	core.LLMAWS.Profile
	core.LLMAWS.Region
	core.LLMAWS.RoleARN
	core.LLMAnthropic.FederationRuleID
	core.LLMAnthropic.OrganizationID
	core.LLMAnthropic.Profile
	core.LLMAnthropic.ServiceAccountID
	core.LLMAnthropic.WorkspaceID
	core.LLMAzure.ClientID
	core.LLMAzure.Cloud
	core.LLMAzure.ManagedIdentityResourceID
	core.LLMAzure.ResourceName
	core.LLMAzure.Scope
	core.LLMAzure.TenantID
	core.LLMEndpoint.API
	core.LLMEndpoint.Provider
	core.LLMEndpoint.Auth
	core.LLMEndpoint.Model
	core.LLMEndpoint.ReasoningEffort
	core.LLMEndpoint.SystemPrompt
	core.LLMEndpoint.UserPrompt
	core.LLMGoogle.ImpersonateServiceAccount
	core.LLMGoogle.Location
	core.LLMGoogle.Project
	core.LLMOpenAI.IdentityProviderID
	core.LLMOpenAI.ServiceAccountID
	core.LLMSignIn.ClientID
	core.PublicationDelay.Delay
	core.VDLM2ConnectionConfig.SelectedFields
	filters.BuiltinFilter.ASSStatus
	filters.BuiltinFilter.EmergencyStatus
	filters.BuiltinFilter.ExcludeFlightNumbers
	filters.BuiltinFilter.ExcludeFlightPrefixes
	filters.BuiltinFilter.ExcludeLabels
	filters.BuiltinFilter.ExcludeStationIDs
	filters.BuiltinFilter.ExcludeTailCodes
	filters.BuiltinFilter.Expression
	filters.BuiltinFilter.FlightNumber
	filters.BuiltinFilter.FlightNumbers
	filters.BuiltinFilter.FlightPrefixes
	filters.BuiltinFilter.Kinds
	filters.BuiltinFilter.Labels
	filters.BuiltinFilter.RequireAllRegexMatches
	filters.BuiltinFilter.RequireAllTerms
	filters.BuiltinFilter.RequireRegexMatches.Terms
	filters.BuiltinFilter.RequireTerms.Terms
	filters.BuiltinFilter.Squawks
	filters.BuiltinFilter.StationID
	filters.BuiltinFilter.StationIDs
	filters.BuiltinFilter.TailCode
	filters.BuiltinFilter.TailCodes
	filters.BuiltinFilter.WatchlistCategories
	filters.CooldownFilter.By
	filters.FieldCondition.Field
	filters.FieldCondition.Op
	filters.FieldCondition.Value
	filters.FieldCondition.Values
	filters.FilterStep.SelectedFields
	filters.GeofenceFilter.Mode
	filters.GeofenceZone.Center
	filters.GeofenceZone.Name
	filters.GeofenceZone.Polygon
	filters.WordAlert.ExcludePhrases
	filters.WordAlert.Packs
	filters.WordAlert.Regexes
	filters.WordAlert.SkipLabels
	filters.WordAlert.Words
	receivers.AppriseReceiver.BodyGoTemplate
	receivers.AppriseReceiver.Format
	receivers.AppriseReceiver.Tag
	receivers.AppriseReceiver.TitleGoTemplate
	receivers.AppriseReceiver.Type
	receivers.AppriseReceiver.Username
	receivers.BlueskyReceiver.Identifier
	receivers.BlueskyReceiver.PostGoTemplate
	receivers.BlueskyReceiver.Service
	receivers.DiscordReceiver.EmbedColorFacetFields
	receivers.DiscordReceiver.EmbedColorGradientField
	receivers.DiscordReceiver.EmergencyRoleID
	receivers.DiscordReceiver.MessageGoTemplate
	receivers.DiscordReceiver.TimestampStyle
	receivers.ForwardReceiver.Address
	receivers.ForwardReceiver.InstanceID
	receivers.ForwardReceiver.Protocol
	receivers.MQTTReceiver.ClientID
	receivers.MQTTReceiver.TopicPrefix
	receivers.MQTTReceiver.Username
	receivers.MastodonReceiver.PostGoTemplate
	receivers.MastodonReceiver.Server
	receivers.MastodonReceiver.Visibility
	receivers.MatrixReceiver.Homeserver
	receivers.MatrixReceiver.MessageGoTemplate
	receivers.MatrixReceiver.RoomID
	receivers.NewRelicReceiver.CustomEventType
	receivers.RedactStep.Identifiers
	receivers.RedactStep.Patterns
	receivers.RedactStep.Text
	receivers.TelegramReceiver.ChatID
	receivers.TelegramReceiver.MessageGoTemplate
	receivers.TelegramReceiver.ParseMode
	receivers.WebHookReceiver.Method
	receivers.WebHookReceiver.PayloadGoTemplate
	receivers.WebHookReceiverHeaders.Name
`)

func lines(text string) map[string]bool {
	set := map[string]bool{}
	for _, line := range strings.Fields(text) {
		set[line] = true
	}
	return set
}
