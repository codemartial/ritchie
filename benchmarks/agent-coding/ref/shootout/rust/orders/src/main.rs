use std::fmt;
use std::sync::Arc;
use std::thread;

#[derive(Debug)]
enum Failure {
    UnknownSku { sku: String },
    OutOfStock { sku: String, left: i64 },
}

impl fmt::Display for Failure {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        match self {
            Failure::UnknownSku { sku } => write!(f, "unknown {sku}"),
            Failure::OutOfStock { sku, left } => write!(f, "only {left} {sku} left"),
        }
    }
}

struct Pricing;

impl Pricing {
    fn price(sku: &str) -> Result<i64, Failure> {
        match sku {
            "pen" => Ok(3),
            "pad" => Ok(7),
            "ink" => Ok(12),
            _ => Err(Failure::UnknownSku { sku: sku.to_string() }),
        }
    }

    fn check(sku: &str, qty: i64) -> Result<(), Failure> {
        let have = match sku {
            "pen" => 10,
            "pad" => 2,
            "ink" => 5,
            _ => return Err(Failure::UnknownSku { sku: sku.to_string() }),
        };
        if qty > have {
            return Err(Failure::OutOfStock { sku: sku.to_string(), left: have });
        }
        Ok(())
    }
}

struct Orders;

impl Orders {
    fn total(skus: &[String], qtys: &[i64]) -> Result<i64, Failure> {
        let lines: Vec<Result<i64, Failure>> = thread::scope(|s| {
            let handles: Vec<_> = skus
                .iter()
                .zip(qtys)
                .map(|(sku, &qty)| {
                    s.spawn(move || {
                        Pricing::check(sku, qty)?;
                        Ok(Pricing::price(sku)? * qty)
                    })
                })
                .collect();
            handles.into_iter().map(|h| h.join().unwrap()).collect()
        });
        lines.into_iter().sum()
    }
}

fn solve() -> String {
    let orders: [(&[&str], &[i64]); 4] = [
        (&["pen", "pad"], &[4, 1]),
        (&["pad"], &[3]),
        (&["ink", "glue"], &[1, 1]),
        (&["pen", "ink"], &[10, 5]),
    ];
    let mut out = Vec::new();
    for (i, (skus, qtys)) in orders.iter().enumerate() {
        let skus: Vec<String> = skus.iter().map(|s| s.to_string()).collect();
        match Orders::total(&skus, qtys) {
            Ok(t) => out.push(format!("order {i}: total {t}")),
            Err(e) => out.push(format!("order {i}: {e}")),
        }
    }
    out.join("\n")
}

/// The text of the JSON array that follows "key": in body.
fn array<'a>(body: &'a str, key: &str) -> Option<&'a str> {
    let at = body.find(&format!("\"{key}\""))?;
    let rest = &body[at..];
    let open = rest.find('[')?;
    let close = rest.find(']')?;
    Some(&rest[open + 1..close])
}

fn parse(body: &str) -> Option<(Vec<String>, Vec<i64>)> {
    let skus: Vec<String> = array(body, "skus")?
        .split(',')
        .map(|s| s.trim().trim_matches('"').to_string())
        .filter(|s| !s.is_empty())
        .collect();
    let qtys: Vec<i64> = array(body, "qtys")?
        .split(',')
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(|s| s.parse().ok())
        .collect::<Option<_>>()?;
    (skus.len() == qtys.len()).then_some((skus, qtys))
}

fn serve() {
    let port = std::env::var("ORDERS_PORT").ok().filter(|p| !p.is_empty()).unwrap_or_else(|| "7824".to_string());
    let addr = format!("127.0.0.1:{port}");
    let server = Arc::new(tiny_http::Server::http(addr.as_str()).unwrap_or_else(|e| panic!("listen on {addr}: {e}")));
    let workers: Vec<_> = (0..4)
        .map(|_| {
            let server = Arc::clone(&server);
            thread::spawn(move || {
                for mut req in server.incoming_requests() {
                    let mut body = String::new();
                    let _ = req.as_reader().read_to_string(&mut body);
                    let (status, text) = if req.url() != "/solution/Orders/total" {
                        (404, "not found".to_string())
                    } else {
                        match parse(&body) {
                            None => (400, "malformed order".to_string()),
                            Some((skus, qtys)) => match Orders::total(&skus, &qtys) {
                                Ok(t) => (200, t.to_string()),
                                Err(e) => (422, e.to_string()),
                            },
                        }
                    };
                    let _ = req.respond(tiny_http::Response::from_string(text).with_status_code(status));
                }
            })
        })
        .collect();
    for w in workers {
        let _ = w.join();
    }
}

fn main() {
    let mut total = 0;
    let mut last = String::new();
    for _ in 0..100_000 {
        last = solve();
        total += last.len();
    }
    println!("{last}");
    println!("checksum {total}");
    serve();
}
