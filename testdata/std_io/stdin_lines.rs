use std::io::{self, BufRead, Read, Write};

fn main() {
    let stdin = io::stdin();
    let mut first = "".to_string();
    let n = stdin.read_line(&mut first).unwrap();
    println!("read {} bytes: {:?}", n, first);

    let mut second = "".to_string();
    let n = stdin.lock().read_line(&mut second).unwrap();
    println!("read {} bytes: {:?}", n, second);

    let mut count = 0;
    let mut collected: Vec<String> = Vec::new();
    for line in stdin.lock().lines() {
        let line = line.unwrap();
        count += 1;
        if line == "STOP" {
            println!("stop marker after {} lines", count);
            break;
        }
        collected.push(line);
    }
    println!("{:?}", collected);

    let mut rest = "".to_string();
    let n = io::stdin().read_to_string(&mut rest).unwrap();
    println!("rest {} bytes: {:?}", n, rest);

    let mut eof = "".to_string();
    let n = io::stdin().read_line(&mut eof).unwrap();
    println!("at eof: {} {:?}", n, eof);

    print!("no newline yet");
    io::stdout().flush().unwrap();
    println!();
    let out = io::stdout();
    let mut lock = out.lock();
    writeln!(lock, "locked {}", 1).unwrap();
    write!(lock, "{}-{}\n", "a", 2).unwrap();
}
