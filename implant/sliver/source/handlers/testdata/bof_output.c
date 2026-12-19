extern void BeaconOutput(int type, char *data, int length);

/* Only echo test arguments and fixed bytes through the host output callback. */
void go(char *args, int length) {
    if (length != 4) {
        return;
    }

    BeaconOutput(0, args, length);
    unsigned char record[5] = {
        (unsigned char)args[0], (unsigned char)args[1], 0, 0, 0xff
    };
    for (int sequence = 0; sequence < 16; sequence++) {
        record[2] = (unsigned char)sequence;
        BeaconOutput(0x1e, (char *)record, sizeof(record));
    }
    BeaconOutput(0x20, (char *)0, 0);
    BeaconOutput(13, args, length);
}
