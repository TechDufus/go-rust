// #[repr(u8)] enums have the size and stride of u8: [u8; N] reinterprets as
// [E; N] through a pointer cast (tinystr to_ascii_byte_array), and an [E]
// slice viewed as *const u8 reads the discriminants. Word-sized bit tricks
// over the bytes (from_ne_bytes, leading_zeros, to_le/from_le) as in tinystr.
#[repr(u8)]
#[derive(Clone, Copy, PartialEq, Debug)]
enum AB {
    B0 = 0,
    B72 = 72,
    B85 = 85,
    B101 = 101,
    B108 = 108,
    B111 = 111,
    B115 = 115,
    B117 = 117,
}

impl AB {
    const unsafe fn to_array<const N: usize>(bytes: &[u8; N]) -> [AB; N] {
        *(bytes as *const [u8; N] as *const [AB; N])
    }
}

#[repr(transparent)]
struct A4(u32);

impl A4 {
    const fn from_ascii_bytes<const N: usize>(src: &[AB; N]) -> Self {
        let mut bytes = [0; 4];
        let mut i = 0;
        while i < N {
            bytes[i] = src[i] as u8;
            i += 1;
        }
        Self(u32::from_ne_bytes(bytes))
    }
    const fn len(&self) -> usize {
        (4 - self.0.leading_zeros() / 8) as usize
    }
    const fn titlecase(&self) -> [AB; 4] {
        let word = self.0.to_le();
        let mask = ((word + 0x3f3f_3f1f) & !(word + 0x2525_2505) & 0x8080_8080) >> 2;
        let result = (word | mask) & !(0x20 & mask);
        unsafe { AB::to_array(&u32::from_le(result).to_ne_bytes()) }
    }
}

struct Tiny<const N: usize> {
    bytes: [AB; N],
}

impl<const N: usize> Tiny<N> {
    fn len(&self) -> usize {
        A4::from_ascii_bytes(&self.bytes).len()
    }
    fn as_utf8(&self) -> &[u8] {
        unsafe { std::slice::from_raw_parts(self.bytes.as_slice().as_ptr() as *const u8, self.len()) }
    }
    fn as_str(&self) -> &str {
        unsafe { std::str::from_utf8_unchecked(self.as_utf8()) }
    }
}

fn main() {
    let t = Tiny::<4> { bytes: [AB::B117, AB::B115, AB::B0, AB::B0] };
    let a = A4::from_ascii_bytes(&t.bytes);
    println!("{:#x} {} {}", a.0, a.len(), t.len());
    println!("{:?}", a.titlecase());
    println!("{:?} {}", t.as_utf8(), t.as_str());
    let h = Tiny::<4> { bytes: [AB::B72, AB::B101, AB::B108, AB::B0] };
    println!("{} {}", h.len(), h.as_str());
}
