// A const generic argument inferred from how a match arm uses the binding:
// `match Tiny::try_from_utf8(b) { Ok(s) if s.ok() => Some(W(s.lower())), .. }`
// (icu_locale_core's impl_tinystr_subtag!).
#[derive(Debug, Clone, Copy)]
struct Tiny<const N: usize> {
    bytes: [u8; N],
}

impl<const N: usize> Tiny<N> {
    const fn try_from_utf8(b: &[u8]) -> Result<Self, ()> {
        if b.len() > N {
            return Err(());
        }
        let mut out = [0u8; N];
        let mut i = 0;
        while i < b.len() {
            out[i] = b[i];
            i += 1;
        }
        Ok(Self { bytes: out })
    }
    const fn ok(&self) -> bool {
        self.bytes[0] != b'!'
    }
    const fn lower(&self) -> Self {
        let mut out = self.bytes;
        let mut i = 0;
        while i < N {
            out[i] = out[i].to_ascii_lowercase();
            i += 1;
        }
        Self { bytes: out }
    }
}

#[derive(Debug)]
struct W(Tiny<4>);

fn direct(b: &[u8]) -> Option<W> {
    match Tiny::try_from_utf8(b) {
        Ok(s) => Some(W(s)),
        _ => None,
    }
}

fn via_method(b: &[u8]) -> Option<W> {
    match Tiny::try_from_utf8(b) {
        Ok(s) if s.ok() => Some(W(s.lower())),
        _ => None,
    }
}

fn main() {
    println!("{:?}", direct(b"ab"));
    println!("{:?} {:?} {:?}", via_method(b"AB"), via_method(b"!x"), via_method(b"toolong"));
}
