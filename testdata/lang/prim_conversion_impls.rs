// `u32::from(x)` / `char::try_from(x)` when the crate also implements From /
// TryFrom for the primitive (potential_utf): the argument type picks the
// user impl, primitive arguments keep std conversions.
#[derive(Clone, Copy, Debug)]
struct Cp(u32);

impl From<Cp> for u32 {
    fn from(c: Cp) -> u32 {
        c.0 + 1000
    }
}

impl TryFrom<Cp> for char {
    type Error = core::char::CharTryFromError;
    fn try_from(c: Cp) -> Result<char, Self::Error> {
        char::try_from(u32::from(c) - 1000)
    }
}

impl Cp {
    fn try_to_char(self) -> Result<char, core::char::CharTryFromError> {
        char::try_from(self)
    }
}

fn main() {
    println!("{}", u32::from(Cp(5)));
    println!("{} {}", u32::from(7u8), u32::from('a'));
    println!("{:?} {:?}", Cp(0x41).try_to_char(), Cp(0xD800).try_to_char().is_err());
    println!("{:?} {:?}", char::try_from(0x42u32), char::try_from(0x110000u32).is_err());
    println!("{:?} {:?}", u8::try_from(300u32).is_err(), i8::try_from(-5i64));
}
