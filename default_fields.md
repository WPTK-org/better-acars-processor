# Default Fields

> [!NOTE] 
> This file is generated like [schema.json](schema.json) and
> [config_all_options.yaml](config_all_options.yaml). Every available field for
> every step that adds fields is listed.

> [!TIP]
> Any fields starting with "ACARSProcessor." are common fields added by
> ACARSProcessor to make it easier to work with different modules that do the
> same thing, for example ADSB-Exchange and Tar1090 both generating aircraft
> distances.

## Sources

### ACARS Messages

- ACARSMessage.ASSStatus
- ACARSMessage.Acknowledge
- ACARSMessage.AircraftTailCode
- ACARSMessage.App.ACARSRouterUUID
- ACARSMessage.App.ACARSRouterVersion
- ACARSMessage.App.Name
- ACARSMessage.App.Proxied
- ACARSMessage.App.ProxiedBy
- ACARSMessage.App.Version
- ACARSMessage.BlockID
- ACARSMessage.Channel
- ACARSMessage.Departure
- ACARSMessage.Destination
- ACARSMessage.ETA
- ACARSMessage.ErrorCode
- ACARSMessage.FlightNumber
- ACARSMessage.FrequencyMHz
- ACARSMessage.From
- ACARSMessage.GateIn
- ACARSMessage.GateOut
- ACARSMessage.HasACARS
- ACARSMessage.ICAO
- ACARSMessage.Kind
- ACARSMessage.Label
- ACARSMessage.Libacars
- ACARSMessage.MFI
- ACARSMessage.MessageNumber
- ACARSMessage.MessageText
- ACARSMessage.Mode
- ACARSMessage.Model.DeletedAt.Valid
- ACARSMessage.Model.ID
- ACARSMessage.More
- ACARSMessage.Partial
- ACARSMessage.Processed
- ACARSMessage.SignaldBm
- ACARSMessage.StationID
- ACARSMessage.Sublabel
- ACARSMessage.Timestamp
- ACARSMessage.WheelsOff
- ACARSMessage.WheelsOn
- ACARSProcessor.ACARSDramaTailNumberLink
- ACARSProcessor.ARINC622
- ACARSProcessor.BlockID
- ACARSProcessor.DepartureAirport
- ACARSProcessor.DestinationAirport
- ACARSProcessor.ETA
- ACARSProcessor.FlightNumber
- ACARSProcessor.FrequencyHz
- ACARSProcessor.FrequencyMHz
- ACARSProcessor.From
- ACARSProcessor.GateInTime
- ACARSProcessor.GateOutTime
- ACARSProcessor.ICAO
- ACARSProcessor.ImageLink
- ACARSProcessor.Kind
- ACARSProcessor.Label
- ACARSProcessor.Libacars
- ACARSProcessor.MFI
- ACARSProcessor.MessageNumber
- ACARSProcessor.MessageText
- ACARSProcessor.Mode
- ACARSProcessor.Partial
- ACARSProcessor.PhotosLink
- ACARSProcessor.ReceivedAtISO8601
- ACARSProcessor.SignalLeveldBm
- ACARSProcessor.StationId
- ACARSProcessor.Sublabel
- ACARSProcessor.TailCode
- ACARSProcessor.ThumbnailLink
- ACARSProcessor.TrackingLink
- ACARSProcessor.TranslateLink
- ACARSProcessor.UnixTimestamp
- ACARSProcessor.UnixTimestampMs
- ACARSProcessor.WheelsOffTime
- ACARSProcessor.WheelsOnTime

### VDLM2 Messages

- ACARSProcessor.ACARSDramaTailNumberLink
- ACARSProcessor.ARINC622
- ACARSProcessor.BlockID
- ACARSProcessor.FlightNumber
- ACARSProcessor.FrequencyHz
- ACARSProcessor.FrequencyMHz
- ACARSProcessor.From
- ACARSProcessor.ICAO
- ACARSProcessor.ImageLink
- ACARSProcessor.Kind
- ACARSProcessor.Label
- ACARSProcessor.MFI
- ACARSProcessor.MessageNumber
- ACARSProcessor.MessageText
- ACARSProcessor.Mode
- ACARSProcessor.NoiseLevel
- ACARSProcessor.Partial
- ACARSProcessor.PhotosLink
- ACARSProcessor.ReceivedAtISO8601
- ACARSProcessor.SignalLeveldBm
- ACARSProcessor.StationId
- ACARSProcessor.Sublabel
- ACARSProcessor.TailCode
- ACARSProcessor.ThumbnailLink
- ACARSProcessor.TrackingLink
- ACARSProcessor.TranslateLink
- ACARSProcessor.UnixTimestamp
- ACARSProcessor.UnixTimestampMs
- ACARSProcessor.X25
- ACARSProcessor.XID
- VDLM2Message.From
- VDLM2Message.HasACARS
- VDLM2Message.ICAO
- VDLM2Message.Kind
- VDLM2Message.Model.DeletedAt.Valid
- VDLM2Message.Model.ID
- VDLM2Message.Partial
- VDLM2Message.Processed
- VDLM2Message.VDL2.AVLC.ACARS.ARINC622
- VDLM2Message.VDL2.AVLC.ACARS.Acknowledge
- VDLM2Message.VDL2.AVLC.ACARS.BlockID
- VDLM2Message.VDL2.AVLC.ACARS.CRCOK
- VDLM2Message.VDL2.AVLC.ACARS.Error
- VDLM2Message.VDL2.AVLC.ACARS.FlightNumber
- VDLM2Message.VDL2.AVLC.ACARS.Label
- VDLM2Message.VDL2.AVLC.ACARS.MFI
- VDLM2Message.VDL2.AVLC.ACARS.MessageNumber
- VDLM2Message.VDL2.AVLC.ACARS.MessageNumberSequence
- VDLM2Message.VDL2.AVLC.ACARS.MessageText
- VDLM2Message.VDL2.AVLC.ACARS.Mode
- VDLM2Message.VDL2.AVLC.ACARS.More
- VDLM2Message.VDL2.AVLC.ACARS.ReassemblyStatus
- VDLM2Message.VDL2.AVLC.ACARS.Registration
- VDLM2Message.VDL2.AVLC.ACARS.Sublabel
- VDLM2Message.VDL2.AVLC.CR
- VDLM2Message.VDL2.AVLC.Destination.Address
- VDLM2Message.VDL2.AVLC.Destination.Type
- VDLM2Message.VDL2.AVLC.FrameType
- VDLM2Message.VDL2.AVLC.Poll
- VDLM2Message.VDL2.AVLC.RSequence
- VDLM2Message.VDL2.AVLC.SSequence
- VDLM2Message.VDL2.AVLC.Source.Address
- VDLM2Message.VDL2.AVLC.Source.Status
- VDLM2Message.VDL2.AVLC.Source.Type
- VDLM2Message.VDL2.AVLC.X25
- VDLM2Message.VDL2.AVLC.XID
- VDLM2Message.VDL2.App.ACARSRouterUUID
- VDLM2Message.VDL2.App.ACARSRouterVersion
- VDLM2Message.VDL2.App.Name
- VDLM2Message.VDL2.App.Proxied
- VDLM2Message.VDL2.App.ProxiedBy
- VDLM2Message.VDL2.App.Version
- VDLM2Message.VDL2.BurstLengthOctets
- VDLM2Message.VDL2.FrequencyHz
- VDLM2Message.VDL2.FrequencySkew
- VDLM2Message.VDL2.HDRBitsFixed
- VDLM2Message.VDL2.Index
- VDLM2Message.VDL2.NoiseLevel
- VDLM2Message.VDL2.OctetsCorrectedByFEC
- VDLM2Message.VDL2.SignalLevel
- VDLM2Message.VDL2.Station
- VDLM2Message.VDL2.Timestamp.Microseconds
- VDLM2Message.VDL2.Timestamp.UnixTimestamp

## Annotators

### ADSBExchangeAnnotator

- ACARSProcessor.AircraftDistanceKm
- ACARSProcessor.AircraftDistanceMi
- ACARSProcessor.AircraftDistanceNm
- ACARSProcessor.AircraftGeolocation
- ACARSProcessor.AircraftLatitude
- ACARSProcessor.AircraftLongitude
- ADSBExchangeAnnotator.APITimestamp
- ADSBExchangeAnnotator.AircraftDistanceKm
- ADSBExchangeAnnotator.AircraftDistanceMi
- ADSBExchangeAnnotator.AircraftDistanceNm
- ADSBExchangeAnnotator.AircraftGeolocation
- ADSBExchangeAnnotator.AircraftGeolocationLatitude
- ADSBExchangeAnnotator.AircraftGeolocationLongitude
- ADSBExchangeAnnotator.CacheTime
- ADSBExchangeAnnotator.Message
- ADSBExchangeAnnotator.ServerProcessingTime
- ADSBExchangeAnnotator.TotalAircraftResults

### Tar1090Annotator

- ACARSProcessor.AircraftDistanceKm
- ACARSProcessor.AircraftDistanceMi
- ACARSProcessor.AircraftDistanceNm
- ACARSProcessor.AircraftGeolocation
- ACARSProcessor.AircraftLatitude
- ACARSProcessor.AircraftLongitude
- Tar1090.AircraftDistanceKm
- Tar1090.AircraftDistanceMi
- Tar1090.AircraftDistanceNm
- Tar1090.AircraftGeolocation
- Tar1090.AircraftGeolocationLatitude
- Tar1090.AircraftGeolocationLongitude
- Tar1090.Messages
- Tar1090.Now
