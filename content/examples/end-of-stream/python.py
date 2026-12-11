dec = Decoder(buf)
records = []
try:
    while True:
        records.append(dec.decode())
except EndOfStreamError:
    pass    # stream exhausted; a truncated stream raises GobDecodeError
