// `let mut enclosing = None;` typed by `scratch.extend(enclosing.take())` with
// scratch: Vec<u8> (serde_json Deserializer::ignore_value).
fn ignore(input: &[u8]) -> Result<usize, String> {
    let mut scratch: Vec<u8> = Vec::new();
    let mut enclosing = None;
    let mut n = 0;
    let mut pos = 0;
    loop {
        if pos >= input.len() {
            return Err("eof".into());
        }
        let peek = input[pos];
        pos += 1;
        let frame = match peek {
            b'n' => None,
            frame @ (b'[' | b'{') => {
                scratch.extend(enclosing.take());
                Some(frame)
            }
            _ => return Err("bad".into()),
        };
        let (mut accept_comma, mut frame) = match frame {
            Some(frame) => (false, frame),
            None => match enclosing.take() {
                Some(frame) => (true, frame),
                None => return Ok(n),
            },
        };
        loop {
            n += 1;
            if pos < input.len() && input[pos] == b']' && frame == b'[' || pos < input.len() && input[pos] == b'}' && frame == b'{' {
                pos += 1;
                frame = match scratch.pop() {
                    Some(frame) => frame,
                    None => return Ok(n),
                };
                accept_comma = true;
            } else {
                break;
            }
        }
        if accept_comma && frame == b'{' {
            n += 100;
        }
        enclosing = Some(frame);
    }
}

fn main() {
    println!("{:?}", ignore(b"[{n}n]"));
    println!("{:?}", ignore(b"[n]"));
}
