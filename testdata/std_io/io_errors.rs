use std::error::Error;
use std::fmt;
use std::io::{self, ErrorKind, Read};

#[derive(Debug)]
enum AppError {
    Io(io::Error),
    Missing(&'static str),
}

impl fmt::Display for AppError {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        match self {
            AppError::Io(e) => write!(f, "io failure: {}", e),
            AppError::Missing(what) => write!(f, "missing {}", what),
        }
    }
}

impl Error for AppError {}

impl From<io::Error> for AppError {
    fn from(e: io::Error) -> Self {
        AppError::Io(e)
    }
}

fn read_exact_four(data: &[u8]) -> Result<[u8; 4], io::Error> {
    let mut r = data;
    let mut buf = [0u8; 4];
    r.read_exact(&mut buf)?;
    Ok(buf)
}

fn run(data: &[u8]) -> Result<usize, AppError> {
    let b = read_exact_four(data)?;
    if b[0] == 0 {
        return Err(AppError::Missing("header"));
    }
    Ok(b.len())
}

fn boxed(flag: bool) -> Result<(), Box<dyn Error>> {
    if flag {
        Err(Box::new(io::Error::new(ErrorKind::NotFound, "no such thing")))
    } else {
        Err("plain message".into())
    }
}

fn main() -> Result<(), Box<dyn Error>> {
    let e = io::Error::new(ErrorKind::Other, "custom failure");
    println!("{}", e);
    println!("{:?}", e);
    println!("{:?}", e.kind());

    let e2 = io::Error::from(ErrorKind::PermissionDenied);
    println!("{} | {:?}", e2, e2.kind());
    println!("{:?}", io::Error::new(ErrorKind::InvalidInput, "bad").kind() == ErrorKind::InvalidInput);

    println!("{:?}", run(&[1, 2, 3, 4]).map_err(|e| e.to_string()));
    println!("{:?}", run(&[0, 2, 3, 4]).map_err(|e| e.to_string()));
    match run(&[1, 2]) {
        Err(AppError::Io(e)) => println!("io error kind {:?}: {}", e.kind(), e),
        other => println!("unexpected {:?}", other),
    }
    println!("{}", run(&[9]).unwrap_err());

    for flag in [true, false] {
        match boxed(flag) {
            Ok(()) => println!("ok"),
            Err(e) => {
                println!("boxed: {}", e);
                match e.downcast_ref::<io::Error>() {
                    Some(ioe) => println!("is io::Error {:?}", ioe.kind()),
                    None => println!("not an io::Error"),
                }
            }
        }
    }

    let kinds = [ErrorKind::NotFound, ErrorKind::UnexpectedEof, ErrorKind::InvalidData, ErrorKind::WriteZero];
    println!("{:?}", kinds);
    let r: io::Result<u8> = Err(io::Error::new(ErrorKind::UnexpectedEof, "eof"));
    println!("{:?}", r.as_ref().map_err(|e| e.kind()));
    println!("{}", r.is_err());

    let final_err: Result<(), Box<dyn Error>> = Err(Box::new(AppError::Missing("everything")));
    println!("{}", final_err.as_ref().unwrap_err());
    final_err
}
