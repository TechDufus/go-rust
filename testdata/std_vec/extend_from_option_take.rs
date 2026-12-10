// `scratch.extend(enclosing.take())`: the Option argument is evaluated once
// (serde_json Deserializer::ignore_value).
fn ignore(input: &[u8]) -> Vec<u8> {
    let mut scratch: Vec<u8> = Vec::new();
    let mut enclosing = None;
    for &peek in input {
        let frame = match peek {
            b'n' => None,
            frame @ (b'[' | b'{') => {
                scratch.extend(enclosing.take());
                Some(frame)
            }
            _ => None,
        };
        let frame = match frame {
            Some(frame) => frame,
            None => match enclosing.take() {
                Some(frame) => frame,
                None => continue,
            },
        };
        enclosing = Some(frame);
    }
    scratch
}

fn main() {
    println!("{:?}", ignore(b"[{n[x"));
}
