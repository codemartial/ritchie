# Software design problems

Each problem states a starting system and a sequence of changes. The
designer designs the starting system first and then applies the changes in
order, reading one change at a time. Every statement describes what the
organisation needs the software to do. The statements include figures about
volume, people, places, and time, and the designer decides what those
figures require of the design.

## Problem 1: Diagnostic laboratory

### Start

A hospital laboratory receives test requests from the wards of its hospital.
A request identifies a patient, the requesting clinician, and between one
and twelve tests chosen from a catalogue of about 300 blood and urine tests.
A phlebotomist collects the specimens and labels each tube, and the
laboratory records the receipt of each tube. An analyser produces a result
for each test and a technician reviews each result. A result outside the
reference range of its test needs a second review by a pathologist. The
request is complete when every test has a reviewed result, and the clinician
then receives one report for the request. A clinician can add a test to a
request while the specimen has sufficient volume. The laboratory discards a
specimen 7 days after receipt, and a test cannot be added after that. The
laboratory handles about 400 requests per day, and all staff work in one
building.

### Change 1

The laboratory wins the contract for 60 general practices and 4 further
hospitals in the region, and the test catalogue stays the same. Couriers
bring specimens in three runs per day, and one run delivers up to 9,000
tubes that are registered within 30 minutes. The laboratory now handles
about 25,000 requests per day. Clinicians in emergency departments consult a
request repeatedly while its results arrive. A critical result, such as a
potassium level above the alarm threshold, is telephoned to the requesting
clinician within 15 minutes, and the call is recorded against the result
while other tests of the same request are still outstanding.

### Change 2

The laboratory adds microbiology cultures and histology. A technician reads
a culture at 24, 48, and 72 hours and reports a preliminary finding at each
reading. A culture that grows an organism leads to sensitivity tests that
the clinician did not request. In histology, a tissue specimen is embedded
in a block, the block is cut into slides, the slides are stained, and a
pathologist examines them and may order further stains. A histology report
takes between 3 and 10 days. One request often combines a blood count that
takes 40 minutes with a culture and a biopsy. Clinicians receive each result
when it is final.

### Change 3

Genetic tests are performed by a partner institute in another country.
Specimens are shipped in one batch per week and results arrive after 3 to 6
weeks. The partner uses its own identifiers and occasionally asks for a
fresh specimen from the patient. A genetic test requires recorded consent,
and a patient can withdraw consent until sequencing begins. The histology
department becomes a separate unit with its own staff and working hours, and
it also accepts work directly from private clinics that use nothing else
from the laboratory.

### Change 4

Each test is billed to a public insurer, a private insurer, or the patient.
An insurer pays for certain tests once per patient within a period, for
example one glycated haemoglobin test per 90 days, regardless of which
practice or hospital requested the test. The work that histology does for
private clinics is billed under separate contracts with their own price
lists. The finance team closes the accounts each month, and a correction to
a test that was billed in a closed month is billed in the current month.

### Change 5

The public health authority requires a notification within 24 hours of any
positive result for one of 70 notifiable organisms, including results that
arrive from the partner institute. A regional research group studies
antimicrobial resistance and needs an anonymised record of every result
since the first day of the regional contract, together with a daily supply
of new results. A patient can opt out of research at any time, and the
research record then excludes that patient's earlier results as well.

## Problem 2: Live-event ticketing

### Start

A concert hall with 1,800 numbered seats sells tickets for its own
productions, which amount to about 150 performances per year. A customer
selects up to 8 seats for one performance and has 10 minutes to pay, after
which unpaid seats return to sale. Each ticket carries a barcode. An order
can include programme booklets and interval drinks, which the customer
collects at the hall. A customer can exchange tickets for another
performance of the same production until 48 hours before the performance.
Door staff scan tickets at entry, and a ticket admits one person once. Six
box-office staff sell the same seats by telephone and at the counter.

### Change 1

The hall begins to host touring artists, and nothing else about the sale
changes. Sales for an artist open at an announced time. For a popular
artist, about 90,000 people attempt to buy during the first five minutes for
two nights of 1,800 seats each. A customer can hold at most 4 tickets per
artist across all nights. The box-office counter continues to sell during
these openings.

### Change 2

The company takes over an outdoor festival that admits 40,000 people per day
for three days. The festival has no seats. It sells day passes and three-day
passes, 3,000 numbered camping pitches, and parking permits per vehicle per
day. A wristband is posted to the customer three weeks before the festival
or collected at the gate, and it allows the wearer to leave and enter again.
The 60 scanners at the gates stand in fields where the network connection is
lost for several minutes at a time.

### Change 3

A customer who cannot attend can offer tickets for resale. When another
customer buys them, the first customer receives a refund less a fee, the old
barcode stops admitting, and the buyer receives a new barcode. The promoter
of each artist sets a ceiling for the resale price. The hall introduces
season subscriptions, under which a subscriber holds the same seat for 12
performances and pays in instalments. A subscriber can release single nights
for resale, and a missed instalment suspends the remaining nights.

### Change 4

Merchandise is shipped to home addresses from a warehouse that a contractor
operates. Hall customers order drinks from their seats during a performance.
Festival visitors load money on to the wristband and spend it at 200 vendor
stalls. Each stall is an independent business that the company pays once per
week. A visitor can reclaim an unspent balance for 30 days after the
festival.

### Change 5

The revenue of each performance is divided between the venue, the promoter,
and the artist under a contract that combines a guaranteed sum, a percentage
above a threshold, fees, and the taxes of the jurisdiction. Promoters follow
running sales figures while a sale is open. A cancelled performance leads to
refunds of tickets, parking, and camping, and merchandise that has shipped
is not refunded. After a postponement each customer chooses between the new
date and a refund. The tax authority can ask for any sale or refund of the
last 7 years to be reproduced as it was recorded.

### Change 6

The company begins to sell tickets for 25 other venues. Each venue has its
own staff, seating plans, exchange and refund rules, and branding. A
customer uses one account across all venues, and the limit of 4 tickets per
artist applies across every venue of a tour.

## Problem 3: Observatory

### Start

A university operates one optical telescope. Twice per year astronomers
submit proposals, and each proposal lists targets by coordinates, an
instrument configuration, the hours requested, and the required conditions,
such as moon phase and atmospheric steadiness. A committee of 8 ranks the
proposals and awards the roughly 1,500 hours of the semester in rank order.
Each afternoon a staff astronomer builds the plan for the night from the
awarded proposals. The operator executes the observations, and every
exposure is recorded with the conditions under which it was taken. An
observation taken outside its required conditions is repeated and does not
count against the award. A proposal ends when its hours are used or the
semester ends. The astronomer downloads the exposure files and has exclusive
access to them for 12 months, after which they are public.

### Change 1

The telescope receives a new camera, and the functions of the system stay
the same. The camera produces 2,000 exposures of 1.2 GB each per night,
where the earlier camera produced 200 exposures per night. The plan for the
night is recomputed several times per hour as the conditions change. Each
round now attracts about 600 proposals from 30 countries, and most of them
are submitted during the last hour before the deadline.

### Change 2

The observatory delivers processed data. Each exposure is combined with
calibration frames from the same night to produce a calibrated image.
Several calibrated images of one target are combined into a stacked image
and a catalogue of detected sources. The calibration software is revised
twice per year, and every earlier exposure is then processed again, which
takes several weeks for the whole archive. An astronomer cites in a
publication the exact version of each product used, and a reader can
retrieve that version.

### Change 3

Gravitational-wave detectors and satellites issue alerts for short-lived
phenomena. The telescope begins to observe the alert position within 5
minutes and interrupts the observation in progress, and the interrupted
proposal receives its lost time back. Several teams hold rights to the same
kinds of alert. A survey programme takes 40% of the telescope time for 5
years, follows a fixed pattern of sky positions without individual
proposals, and releases its data to the public immediately.

### Change 4

The university joins a consortium with two telescopes in other countries.
Each telescope keeps its own operators, committee, instruments, scheduling
staff, and rules for time lost to weather. One proposal can request time on
several telescopes. A coordinated observation requires two telescopes to
observe the same target within 2 hours of each other. Partner institutions
receive time in proportion to their funding share, and the shares are
accounted once per year.

### Change 5

About 20,000 external users query the archive, whose catalogues hold 4
billion sources. A product that is derived from both public survey data and
exclusive data remains exclusive until the last exclusive period among its
inputs ends. Funding agencies receive yearly reports of hours per
institution, completion rates, and publications per proposal. An astronomer
discovers a calibration error that affects one instrument during a period of
3 months. The observatory identifies every product derived from the affected
exposures and every publication that cites such a product, and it notifies
the owners.

## Problem 4: Manuscript archive

### Start

A monastery library holds 4,000 medieval manuscripts. A staff of 5
catalogues each manuscript with its shelf mark, title, date range, language,
material, and condition, and with the list of texts that it contains and the
folio range of each text. A scholar books a manuscript for consultation in
the reading room on a given day. One scholar consults a manuscript per day,
and a fragile manuscript needs the approval of the conservator. Staff
photograph folios on request and attach the images to the catalogue record.
Staff correct a catalogue record when a scholar reports a finding, and the
record states who made each correction.

### Change 1

A national grant funds the photography of all 4,000 manuscripts, and the
reading-room procedure stays the same. Four camera teams work in parallel
for three years and produce about 1.2 million folio images of 300 MB each.
The catalogue and the images are published online with a viewer that zooms
to the full resolution. The site receives about 50,000 visitors per month,
and the number rises sharply for a few days when a manuscript appears in the
news.

### Change 2

About 6,000 registered volunteers transcribe folios line by line. Two
volunteers transcribe each line independently, and an editor decides where
they disagree. Many volunteers work on the same well-known manuscript during
the same evening. A transcription marks abbreviations, deletions, marginal
notes, and changes of scribe. The transcription of a folio becomes
searchable when an editor approves it. A scholar annotates regions of an
image and decides whether an annotation is private, shared with a group, or
public.

### Change 3

An editor assembles a critical edition of a text from several manuscripts
that contain it, some of which belong to other libraries. The edition
records the variant readings of each passage. A team of 3 to 10 people
develops an edition over several years and submits it to peer review. A
published edition receives a permanent identifier and does not change, and a
later correction produces a new edition. Volunteers and editors continue to
correct transcriptions after an edition has used them, and a citation of an
edition resolves to the text as it was cited.

### Change 4

Fourteen libraries and archives in 6 countries join the system. Each keeps
its own cataloguing rules, shelf marks, working languages, staff, and rights
policy, and some images are restricted by country or by licence. The same
historical person, place, or work appears under different names in different
catalogues. A scholar proposes that two such records refer to the same
person, place, or work, and other scholars can dispute the proposal. The
system displays both positions together with their evidence.

### Change 5

A manuscript on loan to an exhibition leaves the building. The loan records
an insurance valuation, a condition report before departure and after
return, and the courier. Sensors in the display case report temperature,
humidity, and light every 10 minutes, and a reading outside the limits
alerts the conservator. The manuscript cannot be booked for consultation
during the loan. Conservation treatments are recorded with images taken
before and after. One library receives a restitution claim and assembles the
chain of ownership of each affected manuscript with its sources. This record
is confidential during the legal review, and every change to it carries its
author and date.

### Change 6

Computational researchers receive, once per month, the complete set of
transcriptions and images as it stood on a stated date. They use it to train
handwriting recognition. The resulting software submits transcriptions of
200,000 folios per week, and each of these lines is compared with the
volunteer transcriptions in the same way as a line from a volunteer.

## Problem 5: Farmers' cooperative

### Start

A dairy cooperative has 300 member farms in one valley. A truck collects
milk from each farm every morning. The driver records the litres collected
and takes a sample, and the cooperative laboratory tests the sample for fat,
protein, and bacterial count. Milk above the bacterial limit is not paid
for, and three such results within one month suspend collection from the
farm. Once per month each farmer is paid for the litres delivered at a price
adjusted for quality. Farmers buy feed and veterinary supplies on credit at
the cooperative store, and the cooperative deducts the credit from the
monthly payment. Each farmer holds one membership share and one vote at the
annual meeting.

### Change 1

The cooperative merges with 11 neighbouring cooperatives, and its functions
stay the same. It now has 9,000 member farms and 140 trucks, and it collects
twice per day. Drivers record collections at farm gates on mountain routes
that have no mobile coverage for most of their length. A tanker carries the
mixed milk of about 25 farms, and a tanker that fails the test at the dairy
is traced to the samples of those farms. Farmers look up the delivery and
test results of the day on the same evening. All 9,000 farmers are paid on
the 10th day of the month.

### Change 2

Members begin to deliver other produce. Fruit is harvested during 6 weeks of
the year and graded crate by crate at the packing house. The cooperative
sells fruit at auction on behalf of the farmer, so the price is known
several weeks after delivery. The farmer receives an advance at delivery and
a final settlement after the auction. Grain is delivered once and stored in
a silo for months. The farmer decides when to sell it and pays a storage fee
and a deduction for drying. Many farmers deliver more than one kind of
produce.

### Change 3

The cooperative builds a cheese factory and takes over the packing house.
Each is run as a business with its own manager and also buys from farms that
are not members. When a product batch is recalled, the cooperative
identifies the farms and deliveries that went into it within 4 hours.
Organic certification applies to a single herd or field of a farm from a
given date, and organic and conventional produce are kept apart at every
step. When an inspector suspends a certificate, the suspension takes effect
from the date of the inspection, which can lie several weeks in the past.

### Change 4

The cooperative grants seasonal loans to members against their expected
deliveries. A loan is repaid by deductions from the payments for every kind
of produce, and a farmer keeps at least 40% of each payment. Crop insurance
pays out when the readings of a weather station cross a threshold. The
credit limit of a farmer at the store depends on the value of that farmer's
deliveries of all kinds during the last 12 months. When a member dies or
sells the farm, the shares, loans, and pending settlements pass to a
successor.

### Change 5

Supermarket customers and import regulations require evidence for each
shipment of the farms of origin, the farming practices, and the carbon
footprint, which is computed from deliveries, purchased inputs, and energy
use. The subsidy authority requires a declaration per farmer every quarter.
An auditor can ask for any past payment statement exactly as it was issued,
although price and quality corrections arrive after a statement has been
issued. Members vote electronically, and the weight of a vote is
proportional to the value of the member's deliveries over the last 3 years.
