// An impl param that appears only as the trait's argument (`impl<E: Error>
// IntoSource<E> for u32`, serde's IntoDeserializer) takes the trait's concrete
// declared default (`E = ValueError`) when nothing else binds it.
use std::fmt;
use std::marker::PhantomData;

trait Error: Sized + fmt::Display {
    fn custom(msg: &str) -> Self;
}

#[derive(Debug)]
struct ValueError(String);
impl fmt::Display for ValueError {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        write!(f, "value error: {}", self.0)
    }
}
impl Error for ValueError {
    fn custom(msg: &str) -> Self {
        ValueError(msg.to_string())
    }
}

trait Source {
    type Error: Error;
    fn read_u8(self) -> Result<u8, Self::Error>;
}

struct U32Source<E> {
    v: u32,
    marker: PhantomData<E>,
}

impl<E: Error> Source for U32Source<E> {
    type Error = E;
    fn read_u8(self) -> Result<u8, E> {
        u8::try_from(self.v).map_err(|_| E::custom(&format!("{} does not fit", self.v)))
    }
}

// E only appears as the trait's argument; the trait defaults it.
trait IntoSource<E: Error = ValueError> {
    type Src: Source<Error = E>;
    fn into_source(self) -> Self::Src;
}

impl<E: Error> IntoSource<E> for u32 {
    type Src = U32Source<E>;
    fn into_source(self) -> U32Source<E> {
        U32Source { v: self, marker: PhantomData }
    }
}

fn read<S: Source>(s: S) -> Result<u8, S::Error> {
    s.read_u8()
}

fn main() {
    let n: Result<u8, ValueError> = read(300u32.into_source());
    println!("{}", n.unwrap_err());
    let n: Result<u8, ValueError> = read(200u32.into_source());
    println!("{:?}", n);
}
