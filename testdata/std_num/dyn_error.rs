// Errors behind `Box<dyn Error>`: `{}` uses Display and `{:?}` Debug (derived
// or std's), std parse errors convert through `?`, `&str`/String box into
// errors, and source() defaults to None.
use std::error::Error;
use std::fmt;

#[derive(Debug)]
struct MyErr(u32);
impl fmt::Display for MyErr {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        write!(f, "my error {}", self.0)
    }
}
impl Error for MyErr {}

#[derive(Debug)]
struct Wrapped {
    inner: MyErr,
}
impl fmt::Display for Wrapped {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.write_str("wrapped")
    }
}
impl Error for Wrapped {
    fn source(&self) -> Option<&(dyn Error + 'static)> {
        Some(&self.inner)
    }
}

fn mine(n: u32) -> Result<u32, Box<dyn Error>> {
    if n > 1 {
        return Err(Box::new(MyErr(n)));
    }
    Ok(n)
}

fn parsed(s: &str) -> Result<u8, Box<dyn Error>> {
    let n: u8 = s.parse()?;
    let f: f32 = "1.5".parse()?;
    Ok(n + f as u8)
}

fn main() {
    match mine(3) {
        Ok(_) => {}
        Err(e) => println!("{} / {:?} / {}", e, e, e.source().is_none()),
    }
    for s in ["7", "256", "", "x"] {
        match parsed(s) {
            Ok(v) => println!("ok {}", v),
            Err(e) => println!("{} / {:?}", e, e),
        }
    }
    println!("{:?}", parsed("300"));
    let e: Box<dyn Error> = "plain".into();
    println!("{} / {:?}", e, e);
    let e: Box<dyn Error> = String::from("owned").into();
    println!("{} / {:?}", e, e);
    let w = Wrapped { inner: MyErr(9) };
    let d: &dyn Error = &w;
    println!("{} / {:?}", d, d);
    if let Some(src) = d.source() {
        println!("caused by: {} / {:?}", src, src);
    }
}
