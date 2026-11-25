# MIB sources

## official/

Official Meinberg MIB archive, `meinberg-mibs.zip`, extracted flat (original file names).

- URL: https://www.meinberg.de/download/firmware/lantime/snmp/meinberg-mibs.zip
- Retrieved: 2026-11-23
- SHA-256: `ab8574fbad7055419b3f69b09b26f9b231a56649b8dcb8e436322805863b9363`
- Weekly check: `.github/workflows/mib-check.yml` re-downloads the archive and fails if its SHA-256 changed (`TestArchiveHash/official`, enabled by `TICKTRACE_MIB_DOWNLOAD=1`; every other test run stays offline).

## ietf/

Base modules copied unmodified from net-snmp's `/usr/share/snmp/mibs/` and named after their module:

| File | Origin | RFC |
| --- | --- | --- |
| SNMPv2-SMI | /usr/share/snmp/mibs/SNMPv2-SMI.txt | 2578 |
| SNMPv2-TC | /usr/share/snmp/mibs/SNMPv2-TC.txt | 2579 |
| SNMPv2-CONF | /usr/share/snmp/mibs/SNMPv2-CONF.txt | 2580 |
| SNMPv2-MIB | /usr/share/snmp/mibs/SNMPv2-MIB.txt | 3418 |
