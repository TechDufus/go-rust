// A match arm `Some(b) => b` whose binding has no other use: the arm value
// flows into the match, so the enclosing fn's return type says nothing
// about b (serde_json's `let peek = match tri!(..) { Some(b) => b, .. }`).
macro_rules! tri {
    ($e:expr) => {
        match $e {
            Ok(v) => v,
            Err(e) => return Err(e),
        }
    };
}

#[derive(Debug)]
struct E(u8);

struct P {
    s: Vec<u8>,
    i: usize,
}

impl P {
    fn ws(&mut self) -> Result<Option<u8>, E> {
        Ok(self.s.get(self.i).copied())
    }
    fn any<V: Default + std::fmt::Debug>(&mut self, _v: V) -> Result<(String, V), E> {
        let peek = match tri!(self.ws()) {
            Some(b) => b,
            None => {
                return Err(E(0));
            }
        };
        self.i += 1;
        let value = match peek {
            b'n' => Ok((String::from("null"), V::default())),
            _ => Err(E(9)),
        };
        match value {
            Ok(value) => Ok(value),
            Err(err) => Err(E(err.0 + 1)),
        }
    }
}

fn main() {
    let mut p = P { s: b"nx".to_vec(), i: 0 };
    println!("{:?}", p.any(0u8));
    println!("{:?}", p.any(1u16));
    println!("{:?}", p.any(2i32));
}
