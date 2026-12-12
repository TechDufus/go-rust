// `collect::<Result<Vec<_>, _>>()?` over a closure whose first `?` fixes its
// error type: the `_` error is the items' (not a String default).
#[derive(Debug)]
struct Error(String);

fn parse(s: &str) -> Result<u32, Error> {
    s.parse::<u32>().map_err(|_| Error(format!("bad {}", s)))
}

fn sum(items: &[&str]) -> Result<u32, Error> {
    let vals = items
        .iter()
        .map(|s| {
            let v = parse(s)?;
            Ok(v * 2)
        })
        .collect::<Result<Vec<_>, _>>()?;
    Ok(vals.iter().sum())
}

fn main() {
    println!("{:?}", sum(&["1", "2", "3"]));
    println!("{:?}", sum(&["1", "x"]));
}
