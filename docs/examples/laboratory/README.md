# Laboratory

## Problem

A diagnostic laboratory tests specimens for hospital wards, general
practices, and private clinics. A clinician orders between one and twelve
tests for a patient, and the specimens arrive in labelled tubes. An
analyser or a member of staff produces each result, and a technician
reviews it. A pathologist also reviews a result that is outside its
reference range. The clinician reads each result as soon as it is final,
and one report when the request is complete.

Four other obligations follow from the results:

- A critical result has to be telephoned to the clinician within 15
  minutes.
- Every test is billed once, under the limits of the patient's insurer.
- The public health authority hears of certain infections within 24 hours.
- A research group receives the results under pseudonyms, without the
  patients who opted out.

The design question is how to meet these obligations so that none of them
delays the result of the clinician, and a restart loses none of them.

## System design

The program has four modules in `src/`. `lab` is the top folder, and it
uses the other three.

| Module | Owns |
|---|---|
| `lab` | Requests, tubes, results, reports, the catalogue of tests, and the weekly genetic shipment |
| `histology` | The cases of private clinics, and `Work`, the steps of the work on one specimen of tissue |
| `monitoring` | Notifications to the health authority, and the research record |
| `billing` | Insurers, limits, charges, and month-end summaries |

- **A result belongs to a tube.** `$Request`, `$Samples`, `$Tube`, and
  `$Result` are separate entities, so two people who enter results for
  different tubes of one request change different entities. `$Result`
  holds the ID of its tube, and an ID does not depend on the label.
- **A deadline is a delayed event.** `$Result.result` saves a critical
  result and publishes `CallDue` in one transaction. The event arrives
  when the call is due, and its consumer logs an escalation if nobody has
  telephoned. `$Notification` publishes `Notify`, which sends the
  notification at once, and `Deadline`, which checks later that it was
  sent.
- **The clinician comes before billing.** The consumer of `Final` stores
  the result for the clinician first and calls `billing` last. When
  `billing` raises an error, the consumer logs it, and
  `@Lab.resendCharges` sends the charge again before the month-end
  summary.
- **A charge has a unique key.** `$Charge` has a `unique ChargeKey key`,
  so a charge that is sent twice is stored once. `$Allowance` has the key
  `LimitKey { payer, patient, code }` and holds the claims that count
  towards the limit of one insurer for one patient and one test.
- **One type serves both kinds of histology.** `lab` keeps a
  `histology::Work` for each test on tissue, and `$Case` keeps one for a
  clinic's case. The order of the steps is therefore written once.
- **Domain values have types.** `Patient`, `Clinician`, `Label`, and
  `VolumeUL` are distinct types, so the compiler rejects a patient where
  a clinician is required. `$Finding` holds a `Pseudonym` and has no
  field for the patient.

## Reading order

1. `src/request.ri`, `src/tube.ri`, `src/samples.ri`, and `src/result.ri`
   declare the main entities of `lab`.
2. `src/service.ri` has the methods of `@Lab` and the consumers of its
   events.
3. `src/histology/`, `src/monitoring/`, and `src/billing/` each have one
   file of entities and one file for the service.
4. `src/main.ri` runs the demonstration, with `src/billingdemo.ri` and
   `src/monitoringdemo.ri`.

## Running

```sh
sh test.sh                                      # prints PASS
ritchie run --data= src/lab.ritchie.toml        # prints expected.out
```

`--data=` keeps the store in memory. The demonstration starts from an
empty store, because it creates its own catalogue, patients, and dates.
The program also writes a log to standard error, and the order of the
lines in the log can differ between runs.
