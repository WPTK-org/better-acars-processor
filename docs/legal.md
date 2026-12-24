# Privacy and legal

This is not legal advice.

ACARS and VDL Mode 2 messages are radio transmissions, and they can contain
personal information such as names or medical and passenger details. Receiving
them is one act and re-posting them, to Discord, Mastodon, a webhook or anywhere
else, is another. Either may be restricted where you live. Some examples:

- [47 U.S.C. 605](https://www.law.cornell.edu/uscode/text/47/605)
- [18 U.S.C. 2511(2)(g)](https://www.law.cornell.edu/uscode/text/18/2511)
- [Section 48 of the UK Wireless Telegraphy Act 2006](https://www.legislation.gov.uk/ukpga/2006/36/section/48)
- [Section 5 of the German TDDDG](https://externer-datenschutzbeauftragter-dresden.de/gesetze/en/tdddg/p-5)
- The GDPR

You are responsible for what you receive and publish. If you send data to a
feeder network, check its terms (for example the
[Airframes documentation](https://docs.airframes.io/docs/technology/acars/security)).
Those terms do not move responsibility for re-posting away from you.

Some fields (`ACARSDramaTailNumberLink`, `TrackingLink`, `PhotosLink`) link to
third-party sites by tail number. [THIRD_PARTY_DATA.md](THIRD_PARTY_DATA.md)
covers the data built into the program and the terms of the services it can ask.

The web interface's recording, when you turn it on (`Recording.KeepMegabytes`),
keeps the raw lines the program receives, with their **unredacted** message text,
on disk up to its cap, in the `recording` folder beside the config. A `Redact`
step does not change it. Its messages are the same personal information as above,
now stored, so treat the folder as you would a database of messages and turn it
off, and delete the folder, when you no longer need it.
