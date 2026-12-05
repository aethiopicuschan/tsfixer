package ts

// crcTable is the lookup table of the MPEG-2 CRC-32.
var crcTable = func() (table [256]uint32) {
	for i := range table {
		c := uint32(i) << 24
		for range 8 {
			if c&0x80000000 != 0 {
				c = c<<1 ^ 0x04C11DB7
			} else {
				c <<= 1
			}
		}
		table[i] = c
	}
	return
}()

// CRC32 returns the MPEG-2 CRC-32 of b (polynomial 0x04C11DB7, initial value
// 0xFFFFFFFF, no reflection, no final XOR). A section including its CRC_32
// field yields zero.
func CRC32(b []byte) (crc uint32) {
	crc = 0xFFFFFFFF
	for _, v := range b {
		crc = crc<<8 ^ crcTable[byte(crc>>24)^v]
	}
	return
}
