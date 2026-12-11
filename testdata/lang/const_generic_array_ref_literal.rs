// `let mut out = [0; N]; .. f(&out)` with `f<const N: usize>(b: &[u8; N])`
// (tinystr AsciiByte::to_ascii_byte_array): the literal array takes the
// element type of the borrowed parameter before the borrow is built.
#[derive(Debug, Clone, Copy)]
#[repr(transparent)]
struct AB(u8);

impl AB {
    const unsafe fn to_arr<const N: usize>(bytes: &[u8; N]) -> [AB; N] {
        *(bytes as *const [u8; N] as *const [AB; N])
    }
}

struct S<const N: usize> {
    bytes: [AB; N],
}

impl<const N: usize> S<N> {
    fn parse(code_units: &[u8], allow: bool) -> Result<Self, String> {
        if code_units.len() > N {
            return Err("long".into());
        }
        let mut out = [0; N];
        let mut i = 0;
        let mut found_null = false;
        while i < code_units.len() {
            let b = code_units[i];
            if b == 0 {
                found_null = true;
            } else if b >= 0x80 {
                return Err("nonascii".into());
            }
            out[i] = b;
            i += 1;
        }
        if !allow && found_null {
            return Err("null".into());
        }
        Ok(Self { bytes: unsafe { AB::to_arr(&out) } })
    }
}

fn main() {
    let s = S::<4>::parse(b"ab", true).unwrap();
    println!("{:?}", s.bytes);
    println!("{:?}", S::<4>::parse(b"abcdef", true).err());
}
