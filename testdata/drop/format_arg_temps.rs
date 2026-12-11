// `println!("{:?}", make())`: the argument temporaries drop after the line
// is printed (end of statement), including a Result holding a Drop value.
#[derive(Debug)]
struct Noisy(u8);
impl Drop for Noisy {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

#[derive(Debug)]
struct Wrap {
    v: Vec<u8>,
    n: Noisy,
}

fn make(n: u8) -> Noisy {
    Noisy(n)
}

fn res(n: u8) -> Result<Wrap, String> {
    Ok(Wrap { v: vec![n], n: Noisy(n) })
}

fn main() {
    println!("{:?}", make(1));
    println!("{:?}", Some(make(2)));
    println!("{:?}", res(3));
    let r: Result<Noisy, String> = Ok(make(4));
    println!("{:?}", r);
    println!("end");
}
