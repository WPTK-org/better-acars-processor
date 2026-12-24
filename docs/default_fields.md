# Default Fields

> [!NOTE] 
> This file is generated like [schema.json](../schema.json) and
> [config_all_options.yaml](../examples/config_all_options.yaml). Every available field for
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
- ACARSMessage.FrequencyMHz (MHz)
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
- ACARSMessage.NoiseLevel (dB, relative to the decoder's reference)
- ACARSMessage.Partial
- ACARSMessage.Processed
- ACARSMessage.SignaldBm (dB, relative to the decoder's reference)
- ACARSMessage.SourceTag
- ACARSMessage.StationID
- ACARSMessage.Sublabel
- ACARSMessage.Timestamp
- ACARSMessage.WheelsOff
- ACARSMessage.WheelsOn
- ACARSProcessor.ACARSDramaTailNumberLink
- ACARSProcessor.ARINC622
- ACARSProcessor.AlternateAirport
- ACARSProcessor.ArrivalRunway
- ACARSProcessor.BlockID
- ACARSProcessor.DecodedAltitudeFeet
- ACARSProcessor.DecodedLatitude
- ACARSProcessor.DecodedLongitude
- ACARSProcessor.DecodedPositionSource
- ACARSProcessor.DepartureAirport
- ACARSProcessor.DepartureRunway
- ACARSProcessor.DestinationAirport
- ACARSProcessor.ETA
- ACARSProcessor.FlightNumber
- ACARSProcessor.FrequencyHz (Hz)
- ACARSProcessor.FrequencyMHz (MHz)
- ACARSProcessor.From
- ACARSProcessor.GateInTime
- ACARSProcessor.GateOutTime
- ACARSProcessor.ICAO
- ACARSProcessor.ImageCredit
- ACARSProcessor.ImageLink
- ACARSProcessor.Kind
- ACARSProcessor.Label
- ACARSProcessor.Libacars
- ACARSProcessor.MFI
- ACARSProcessor.MessageNumber
- ACARSProcessor.MessageText
- ACARSProcessor.Mode
- ACARSProcessor.NoiseLevel (dB, relative to the decoder's reference)
- ACARSProcessor.OutsideAirTemperatureC
- ACARSProcessor.Partial
- ACARSProcessor.PhotosLink
- ACARSProcessor.ReceivedAtISO8601
- ACARSProcessor.ReportType
- ACARSProcessor.SignalLeveldB (dB, relative to the decoder's reference)
- ACARSProcessor.SourceTag
- ACARSProcessor.StationId
- ACARSProcessor.Sublabel
- ACARSProcessor.TailCode
- ACARSProcessor.ThumbnailLink
- ACARSProcessor.TrackingLink
- ACARSProcessor.TranslateLink
- ACARSProcessor.TranslatedText
- ACARSProcessor.Translation
- ACARSProcessor.UnixTimestamp (seconds)
- ACARSProcessor.UnixTimestampMs (milliseconds)
- ACARSProcessor.WheelsOffTime
- ACARSProcessor.WheelsOnTime
- ACARSProcessor.WindDirectionDegrees
- ACARSProcessor.WindSpeedKnots

### VDLM2 Messages

- ACARSProcessor.ACARSDramaTailNumberLink
- ACARSProcessor.ARINC622
- ACARSProcessor.AlternateAirport
- ACARSProcessor.ArrivalRunway
- ACARSProcessor.BlockID
- ACARSProcessor.DecodedAltitudeFeet
- ACARSProcessor.DecodedLatitude
- ACARSProcessor.DecodedLongitude
- ACARSProcessor.DecodedPositionSource
- ACARSProcessor.DepartureAirport
- ACARSProcessor.DepartureRunway
- ACARSProcessor.DestinationAirport
- ACARSProcessor.ETA
- ACARSProcessor.FlightNumber
- ACARSProcessor.FrequencyHz (Hz)
- ACARSProcessor.FrequencyMHz (MHz)
- ACARSProcessor.From
- ACARSProcessor.GateInTime
- ACARSProcessor.GateOutTime
- ACARSProcessor.ICAO
- ACARSProcessor.ImageCredit
- ACARSProcessor.ImageLink
- ACARSProcessor.Kind
- ACARSProcessor.Label
- ACARSProcessor.MFI
- ACARSProcessor.MessageNumber
- ACARSProcessor.MessageText
- ACARSProcessor.Mode
- ACARSProcessor.NoiseLevel (dB, relative to the decoder's reference)
- ACARSProcessor.OutsideAirTemperatureC
- ACARSProcessor.Partial
- ACARSProcessor.PhotosLink
- ACARSProcessor.ReceivedAtISO8601
- ACARSProcessor.ReportType
- ACARSProcessor.SignalLeveldB (dB, relative to the decoder's reference)
- ACARSProcessor.StationId
- ACARSProcessor.Sublabel
- ACARSProcessor.TailCode
- ACARSProcessor.ThumbnailLink
- ACARSProcessor.TrackingLink
- ACARSProcessor.TranslateLink
- ACARSProcessor.TranslatedText
- ACARSProcessor.Translation
- ACARSProcessor.UnixTimestamp (seconds)
- ACARSProcessor.UnixTimestampMs (milliseconds)
- ACARSProcessor.WheelsOffTime
- ACARSProcessor.WheelsOnTime
- ACARSProcessor.WindDirectionDegrees
- ACARSProcessor.WindSpeedKnots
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
- VDLM2Message.VDL2.FrequencyHz (Hz)
- VDLM2Message.VDL2.FrequencySkew
- VDLM2Message.VDL2.HDRBitsFixed
- VDLM2Message.VDL2.Index
- VDLM2Message.VDL2.NoiseLevel (dB, relative to the decoder's reference)
- VDLM2Message.VDL2.OctetsCorrectedByFEC
- VDLM2Message.VDL2.SignalLevel (dB, relative to the decoder's reference)
- VDLM2Message.VDL2.Station
- VDLM2Message.VDL2.Timestamp.Microseconds
- VDLM2Message.VDL2.Timestamp.UnixTimestamp (seconds)

## Annotators

### ADSBExchangeAnnotator

- ACARSProcessor.ADSBExchangeLink
- ACARSProcessor.AircraftAltitudeFeet (feet)
- ACARSProcessor.AircraftBarometerAltitudeFeet (feet)
- ACARSProcessor.AircraftDistanceKm (kilometres)
- ACARSProcessor.AircraftDistanceMi (miles)
- ACARSProcessor.AircraftDistanceNm (nautical miles)
- ACARSProcessor.AircraftGeolocation
- ACARSProcessor.AircraftLatitude
- ACARSProcessor.AircraftLongitude
- ACARSProcessor.GoogleMapsLink
- ACARSProcessor.OSMLink
- ACARSProcessor.Tar1090Link
- ADSBExchangeAnnotator.ADSBExchangeLink
- ADSBExchangeAnnotator.APITimestamp
- ADSBExchangeAnnotator.Aircraft.[0].AircraftModel
- ADSBExchangeAnnotator.Aircraft.[0].AircraftTailCode
- ADSBExchangeAnnotator.Aircraft.[0].AircraftTotalModeSMessages
- ADSBExchangeAnnotator.Aircraft.[0].AltimeterBarometerFeet (feet)
- ADSBExchangeAnnotator.Aircraft.[0].AltimeterBarometerRateOfChangeFeet (feet per minute)
- ADSBExchangeAnnotator.Aircraft.[0].AltimeterGeometricFeet (feet)
- ADSBExchangeAnnotator.Aircraft.[0].Emergency
- ADSBExchangeAnnotator.Aircraft.[0].EmitterCategory
- ADSBExchangeAnnotator.Aircraft.[0].FlightNumber
- ADSBExchangeAnnotator.Aircraft.[0].FlightStatusAlert
- ADSBExchangeAnnotator.Aircraft.[0].GeometricVerticalAccuracy
- ADSBExchangeAnnotator.Aircraft.[0].GroundSpeedKnots (knots)
- ADSBExchangeAnnotator.Aircraft.[0].HexCode
- ADSBExchangeAnnotator.Aircraft.[0].Latitude
- ADSBExchangeAnnotator.Aircraft.[0].Longitude
- ADSBExchangeAnnotator.Aircraft.[0].MLAT
- ADSBExchangeAnnotator.Aircraft.[0].NavAltimeterSettingHPa (hPa)
- ADSBExchangeAnnotator.Aircraft.[0].NavAltitudeMCP
- ADSBExchangeAnnotator.Aircraft.[0].NavigationIntegrityCategory
- ADSBExchangeAnnotator.Aircraft.[0].NavigationIntegrityCategoryBarometricAltitude
- ADSBExchangeAnnotator.Aircraft.[0].NavigationalPositionAccuracy
- ADSBExchangeAnnotator.Aircraft.[0].NavigationalVelocityAccuracy
- ADSBExchangeAnnotator.Aircraft.[0].RSSISignalPowerdB (dB, relative to the receiver's full scale)
- ADSBExchangeAnnotator.Aircraft.[0].RadiusOfContainment
- ADSBExchangeAnnotator.Aircraft.[0].SecondsSinceLastMessage (seconds)
- ADSBExchangeAnnotator.Aircraft.[0].SecondsSincePositionUpdated (seconds)
- ADSBExchangeAnnotator.Aircraft.[0].SourceIntegrityLevel
- ADSBExchangeAnnotator.Aircraft.[0].SourceIntegrityLevelType
- ADSBExchangeAnnotator.Aircraft.[0].SpecialPositionIdentification
- ADSBExchangeAnnotator.Aircraft.[0].Squawk
- ADSBExchangeAnnotator.Aircraft.[0].SystemDesignAssurance
- ADSBExchangeAnnotator.Aircraft.[0].TISB
- ADSBExchangeAnnotator.Aircraft.[0].TrueGroundTrack
- ADSBExchangeAnnotator.Aircraft.[0].Type
- ADSBExchangeAnnotator.Aircraft.[0].Version
- ADSBExchangeAnnotator.AircraftDistanceKm (kilometres)
- ADSBExchangeAnnotator.AircraftDistanceMi (miles)
- ADSBExchangeAnnotator.AircraftDistanceNm (nautical miles)
- ADSBExchangeAnnotator.AircraftGeolocation
- ADSBExchangeAnnotator.AircraftGeolocationLatitude
- ADSBExchangeAnnotator.AircraftGeolocationLongitude
- ADSBExchangeAnnotator.CacheTime
- ADSBExchangeAnnotator.GoogleMapsLink
- ADSBExchangeAnnotator.Message
- ADSBExchangeAnnotator.OSMLink
- ADSBExchangeAnnotator.ServerProcessingTime
- ADSBExchangeAnnotator.Tar1090Link
- ADSBExchangeAnnotator.TotalAircraftResults

### Tar1090Annotator

- ACARSProcessor.ADSBExchangeLink
- ACARSProcessor.AircraftAltitudeFeet (feet)
- ACARSProcessor.AircraftBarometerAltitudeFeet (feet)
- ACARSProcessor.AircraftBarometerAltitudeRateFeet (feet per minute)
- ACARSProcessor.AircraftDistanceKm (kilometres)
- ACARSProcessor.AircraftDistanceMi (miles)
- ACARSProcessor.AircraftDistanceNm (nautical miles)
- ACARSProcessor.AircraftGeolocation
- ACARSProcessor.AircraftLatitude
- ACARSProcessor.AircraftLongitude
- ACARSProcessor.GoogleMapsLink
- ACARSProcessor.OSMLink
- ACARSProcessor.Tar1090Link
- Tar1090Annotator.ADSBExchangeLink
- Tar1090Annotator.AircraftDescription
- Tar1090Annotator.AircraftDistanceKm (kilometres)
- Tar1090Annotator.AircraftDistanceMi (miles)
- Tar1090Annotator.AircraftDistanceNm (nautical miles)
- Tar1090Annotator.AircraftGeolocation
- Tar1090Annotator.AircraftGeolocationLatitude
- Tar1090Annotator.AircraftGeolocationLongitude
- Tar1090Annotator.AircraftManufactureYear
- Tar1090Annotator.AircraftOwnerOperator
- Tar1090Annotator.AircraftType
- Tar1090Annotator.Alert
- Tar1090Annotator.AltimeterBarometerFeet (feet)
- Tar1090Annotator.AltimeterBarometerRateFeet (feet per minute)
- Tar1090Annotator.AltimeterGeometricFeet (feet)
- Tar1090Annotator.Callsign
- Tar1090Annotator.Category
- Tar1090Annotator.DirectionFromReceiverDegrees (degrees)
- Tar1090Annotator.DistanceFromReceiverNm (nautical miles)
- Tar1090Annotator.Emergency
- Tar1090Annotator.GVA
- Tar1090Annotator.GoogleMapsLink
- Tar1090Annotator.GroundSpeedKnots (knots)
- Tar1090Annotator.Hex
- Tar1090Annotator.Interesting
- Tar1090Annotator.LADD
- Tar1090Annotator.Latitude
- Tar1090Annotator.Longitude
- Tar1090Annotator.MessageCount
- Tar1090Annotator.Military
- Tar1090Annotator.NACP
- Tar1090Annotator.NACV
- Tar1090Annotator.NICBarometric
- Tar1090Annotator.NavAltitudeMCP
- Tar1090Annotator.NavModes
- Tar1090Annotator.NavQNH (hPa)
- Tar1090Annotator.NavigationIntegrityCategory
- Tar1090Annotator.OSMLink
- Tar1090Annotator.PIA
- Tar1090Annotator.RSSISignalPowerdB (dB, relative to the receiver's full scale)
- Tar1090Annotator.RadiusOfContainment
- Tar1090Annotator.Registration
- Tar1090Annotator.SDA
- Tar1090Annotator.SIL
- Tar1090Annotator.SILType
- Tar1090Annotator.SPI
- Tar1090Annotator.Seen (seconds)
- Tar1090Annotator.SeenPosition (seconds)
- Tar1090Annotator.Squawk
- Tar1090Annotator.Tar1090Link
- Tar1090Annotator.Track
- Tar1090Annotator.Type
- Tar1090Annotator.Version

### ADSBProvidersAnnotator

- ACARSProcessor.ADSBExchangeLink
- ACARSProcessor.AircraftAltitudeFeet (feet)
- ACARSProcessor.AircraftBarometerAltitudeFeet (feet)
- ACARSProcessor.AircraftBarometerAltitudeRateFeet (feet per minute)
- ACARSProcessor.AircraftDistanceKm (kilometres)
- ACARSProcessor.AircraftDistanceMi (miles)
- ACARSProcessor.AircraftDistanceNm (nautical miles)
- ACARSProcessor.AircraftGeolocation
- ACARSProcessor.AircraftLatitude
- ACARSProcessor.AircraftLongitude
- ACARSProcessor.GoogleMapsLink
- ACARSProcessor.OSMLink
- ACARSProcessor.Tar1090Link
- ADSBProvidersAnnotator.ADSBExchangeLink
- ADSBProvidersAnnotator.AircraftDescription
- ADSBProvidersAnnotator.AircraftDistanceKm (kilometres)
- ADSBProvidersAnnotator.AircraftDistanceMi (miles)
- ADSBProvidersAnnotator.AircraftDistanceNm (nautical miles)
- ADSBProvidersAnnotator.AircraftGeolocation
- ADSBProvidersAnnotator.AircraftGeolocationLatitude
- ADSBProvidersAnnotator.AircraftGeolocationLongitude
- ADSBProvidersAnnotator.AircraftManufactureYear
- ADSBProvidersAnnotator.AircraftOwnerOperator
- ADSBProvidersAnnotator.AircraftType
- ADSBProvidersAnnotator.Alert
- ADSBProvidersAnnotator.AltimeterBarometerFeet (feet)
- ADSBProvidersAnnotator.AltimeterBarometerRateFeet (feet per minute)
- ADSBProvidersAnnotator.AltimeterGeometricFeet (feet)
- ADSBProvidersAnnotator.Callsign
- ADSBProvidersAnnotator.Category
- ADSBProvidersAnnotator.Credit
- ADSBProvidersAnnotator.DirectionFromReceiverDegrees (degrees)
- ADSBProvidersAnnotator.DistanceFromReceiverNm (nautical miles)
- ADSBProvidersAnnotator.Emergency
- ADSBProvidersAnnotator.GVA
- ADSBProvidersAnnotator.GoogleMapsLink
- ADSBProvidersAnnotator.GroundSpeedKnots (knots)
- ADSBProvidersAnnotator.Hex
- ADSBProvidersAnnotator.Interesting
- ADSBProvidersAnnotator.LADD
- ADSBProvidersAnnotator.Latitude
- ADSBProvidersAnnotator.Longitude
- ADSBProvidersAnnotator.MessageCount
- ADSBProvidersAnnotator.Military
- ADSBProvidersAnnotator.NACP
- ADSBProvidersAnnotator.NACV
- ADSBProvidersAnnotator.NICBarometric
- ADSBProvidersAnnotator.NavAltitudeMCP
- ADSBProvidersAnnotator.NavModes
- ADSBProvidersAnnotator.NavQNH (hPa)
- ADSBProvidersAnnotator.NavigationIntegrityCategory
- ADSBProvidersAnnotator.OSMLink
- ADSBProvidersAnnotator.PIA
- ADSBProvidersAnnotator.RSSISignalPowerdB (dB, relative to the receiver's full scale)
- ADSBProvidersAnnotator.RadiusOfContainment
- ADSBProvidersAnnotator.Registration
- ADSBProvidersAnnotator.SDA
- ADSBProvidersAnnotator.SIL
- ADSBProvidersAnnotator.SILType
- ADSBProvidersAnnotator.SPI
- ADSBProvidersAnnotator.Seen (seconds)
- ADSBProvidersAnnotator.SeenPosition (seconds)
- ADSBProvidersAnnotator.Source
- ADSBProvidersAnnotator.Squawk
- ADSBProvidersAnnotator.Tar1090Link
- ADSBProvidersAnnotator.Track
- ADSBProvidersAnnotator.Type
- ADSBProvidersAnnotator.Version

### AirlineAnnotator

- ACARSProcessor.AirlineName
- ACARSProcessor.FlightNumberIATA
- ACARSProcessor.FlightNumberICAO
- AirlineAnnotator.AirlineIATA
- AirlineAnnotator.AirlineICAO
- AirlineAnnotator.AirlineName
- AirlineAnnotator.FlightNumberIATA
- AirlineAnnotator.FlightNumberICAO

### ADSBdbAnnotator

- ADSBdbAnnotator.Aircraft.ICAOType
- ADSBdbAnnotator.Aircraft.Manufacturer
- ADSBdbAnnotator.Aircraft.ModeS
- ADSBdbAnnotator.Aircraft.OperatorFlagCode
- ADSBdbAnnotator.Aircraft.OwnerCountry
- ADSBdbAnnotator.Aircraft.PhotoLink
- ADSBdbAnnotator.Aircraft.RegisteredOwner
- ADSBdbAnnotator.Aircraft.Registration
- ADSBdbAnnotator.Aircraft.ThumbnailLink
- ADSBdbAnnotator.Aircraft.Type
- ADSBdbAnnotator.Credit
- ADSBdbAnnotator.Route.Airline.IATA
- ADSBdbAnnotator.Route.Airline.ICAO
- ADSBdbAnnotator.Route.Airline.Name
- ADSBdbAnnotator.Route.Callsign
- ADSBdbAnnotator.Route.CallsignIATA
- ADSBdbAnnotator.Route.CallsignICAO
- ADSBdbAnnotator.Route.Destination.Country
- ADSBdbAnnotator.Route.Destination.IATACode
- ADSBdbAnnotator.Route.Destination.ICAOCode
- ADSBdbAnnotator.Route.Destination.Latitude
- ADSBdbAnnotator.Route.Destination.Longitude
- ADSBdbAnnotator.Route.Destination.Municipality
- ADSBdbAnnotator.Route.Destination.Name
- ADSBdbAnnotator.Route.Origin.Country
- ADSBdbAnnotator.Route.Origin.IATACode
- ADSBdbAnnotator.Route.Origin.ICAOCode
- ADSBdbAnnotator.Route.Origin.Latitude
- ADSBdbAnnotator.Route.Origin.Longitude
- ADSBdbAnnotator.Route.Origin.Municipality
- ADSBdbAnnotator.Route.Origin.Name

### AirframesAnnotator

- AirframesAnnotator.Airline
- AirframesAnnotator.Credit
- AirframesAnnotator.Destination
- AirframesAnnotator.Flight
- AirframesAnnotator.FlightAirline
- AirframesAnnotator.Instruction
- AirframesAnnotator.Manufacturer
- AirframesAnnotator.Model
- AirframesAnnotator.Origin
- AirframesAnnotator.TypeCode

### AircraftDBAnnotator

- AircraftDBAnnotator.Description
- AircraftDBAnnotator.ICAO
- AircraftDBAnnotator.Interesting
- AircraftDBAnnotator.LADD
- AircraftDBAnnotator.Military
- AircraftDBAnnotator.Owner
- AircraftDBAnnotator.PIA
- AircraftDBAnnotator.Registration
- AircraftDBAnnotator.TypeCode
- AircraftDBAnnotator.Year

### FAAAnnotator

- FAAAnnotator.Category
- FAAAnnotator.ICAO
- FAAAnnotator.Manufacturer
- FAAAnnotator.Model
- FAAAnnotator.Owner
- FAAAnnotator.Registration
- FAAAnnotator.State
- FAAAnnotator.Year

### AirportsAnnotator

- AirportsAnnotator.IATA
- AirportsAnnotator.ICAO
- AirportsAnnotator.Names

### WeatherAnnotator

- WeatherAnnotator.FlightCategory
- WeatherAnnotator.METAR
- WeatherAnnotator.Source
- WeatherAnnotator.Station
- WeatherAnnotator.TAF

### GroundStationAnnotator

- ACARSProcessor.GroundStationName
- GroundStationAnnotator.Address
- GroundStationAnnotator.Name

### LabelAnnotator

- ACARSProcessor.LabelDescription
- LabelAnnotator.LabelDescription

### WatchlistAnnotator

- WatchlistAnnotator.CMPG
- WatchlistAnnotator.Category
- WatchlistAnnotator.Credit
- WatchlistAnnotator.Hit
- WatchlistAnnotator.Link
- WatchlistAnnotator.Operator
- WatchlistAnnotator.Tag1
- WatchlistAnnotator.Tag2
- WatchlistAnnotator.Tag3
- WatchlistAnnotator.Type

### LLMAnnotator

- ACARSProcessor.LLMExplanation
- ACARSProcessor.LLMExtracted.Destination
- ACARSProcessor.LLMExtracted.EstimatedArrival
- ACARSProcessor.LLMExtracted.Gate
- ACARSProcessor.LLMExtracted.Origin
- ACARSProcessor.LLMExtracted.Runway
- ACARSProcessor.LLMModelFeedbackText
- ACARSProcessor.LLMProcessedNumber
- ACARSProcessor.LLMProcessedText
- ACARSProcessor.LLMSummary
- ACARSProcessor.LLMTranslation
- ACARSProcessor.LLMYesNoQuestionAnswer
- LLMAnnotator.Explanation
- LLMAnnotator.Extracted.Destination
- LLMAnnotator.Extracted.EstimatedArrival
- LLMAnnotator.Extracted.Gate
- LLMAnnotator.Extracted.Origin
- LLMAnnotator.Extracted.Runway
- LLMAnnotator.ModelFeedbackText
- LLMAnnotator.ProcessedNumber
- LLMAnnotator.ProcessedText
- LLMAnnotator.Summary
- LLMAnnotator.Translation
- LLMAnnotator.YesNoQuestionAnswer
