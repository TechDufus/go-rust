// Const generic arguments inferred from the wanted type: Result<Self, _> /
// Option<Self> returns, `match e { Ok(v) => v, Err(_) => panic!() }`, a
// const item block (tinystr!), and chains of Self:: calls that never name N.
use std::str::FromStr;

#[derive(Debug, Clone, Copy, PartialEq)]
struct Tiny<const N: usize> {
    bytes: [u8; N],
}

#[derive(Debug, PartialEq)]
enum PErr {
    TooLong { max: usize, len: usize },
    NonAscii,
}

impl<const N: usize> Tiny<N> {
    const fn try_from_str(s: &str) -> Result<Self, PErr> {
        Self::try_from_utf8(s.as_bytes())
    }
    const fn try_from_utf8(code_units: &[u8]) -> Result<Self, PErr> {
        Self::inner(code_units, false)
    }
    const fn inner(code_units: &[u8], _allow: bool) -> Result<Self, PErr> {
        if code_units.len() > N {
            return Err(PErr::TooLong { max: N, len: code_units.len() });
        }
        let mut out = [0; N];
        let mut i = 0;
        while i < code_units.len() {
            if code_units[i] >= 0x80 {
                return Err(PErr::NonAscii);
            }
            out[i] = code_units[i];
            i += 1;
        }
        Ok(Self { bytes: out })
    }
    fn len(&self) -> usize {
        self.bytes.iter().position(|&b| b == 0).unwrap_or(N)
    }
}

impl<const N: usize> FromStr for Tiny<N> {
    type Err = PErr;
    fn from_str(s: &str) -> Result<Self, Self::Err> {
        Self::try_from_str(s)
    }
}

macro_rules! tiny {
    ($n:literal, $s:literal) => {{
        const C: Tiny<$n> = {
            match Tiny::try_from_utf8($s.as_bytes()) {
                Ok(s) => s,
                Err(_) => panic!(concat!("bad ", $s)),
            }
        };
        C
    }};
}

fn main() {
    let s: Tiny<8> = "Hello".parse().unwrap();
    println!("{} {:?}", s.len(), s.bytes);
    println!("{:?}", "toolong".parse::<Tiny<4>>());
    println!("{:?}", "héllo".parse::<Tiny<8>>().is_err());
    let t = Tiny::<3>::try_from_str("ab").unwrap();
    println!("{} {:?}", t.len(), t);
    let u = tiny!(4, "us");
    println!("{} {:?}", u.len(), u);
    let v: Tiny<6> = match Tiny::try_from_str("abc") {
        Ok(v) => v,
        Err(_) => panic!(),
    };
    println!("{:?}", v.bytes);
}
