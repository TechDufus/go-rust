use anyhow::{anyhow, bail, ensure, Context, Result};

fn parse(s: &str) -> Result<i32> {
    let n: i32 = s.trim().parse().with_context(|| format!("parsing {:?}", s))?;
    ensure!(n >= 0, "negative: {}", n);
    if n > 100 {
        bail!("too big: {}", n);
    }
    Ok(n * 2)
}

fn chain() -> Result<()> {
    std::fs::read_to_string("/definitely/not/here").context("reading config")?;
    Ok(())
}

fn main() {
    for s in ["21", "x", "-3", "500"] {
        match parse(s) {
            Ok(v) => println!("ok {}", v),
            Err(e) => println!("err {} / {:#}", e, e),
        }
    }
    let e = chain().unwrap_err();
    println!("{} | {}", e, e.chain().count());
    println!("{}", e.root_cause().to_string().contains("No such file"));
    let a = anyhow!("plain {}", 7);
    println!("{:?}", a.to_string());
    let io = std::io::Error::new(std::io::ErrorKind::Other, "boom");
    let wrapped: anyhow::Error = io.into();
    println!("{} {}", wrapped, wrapped.downcast_ref::<std::io::Error>().is_some());
}
