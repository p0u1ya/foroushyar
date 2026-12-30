from app.guard import check_reply, extract_percents, extract_prices, extract_times, extract_urls


def rules(violations):
    return {v.rule for v in violations}


def rec(name, data):
    return {"name": name, "arguments": {}, "ok": True, "data": data, "error": ""}


def test_extract_prices_handles_persian_words_and_rial():
    prices = extract_prices("قیمت ۲۸۵ هزار تومان و ۱٬۲۰۰٬۰۰۰ ریال")
    assert [p[0] for p in prices] == [285000, 120000]


def test_extract_percents_and_times_and_urls():
    assert extract_percents("۱۰٪ یا 15 درصد") == [10, 15]
    assert extract_times("ساعت ۱۰:۳۰ و ساعت ۹ باز هستیم") == ["09:00", "10:30"]
    assert extract_urls("بزنید http://pay.test/pay/p1?token=abc.") == ["http://pay.test/pay/p1?token=abc"]


def test_unverified_price_is_flagged():
    v = check_reply("قیمت این محصول ۲۸۵٬۰۰۰ تومان است.", [])
    assert "unverified_price" in rules(v)


def test_price_backed_by_tool_output_passes():
    records = [rec("search_catalog", {"items": [{"name": "کرم آبرسان صورت", "price_toman": 285000, "stock": 12}]})]
    assert check_reply("کرم آبرسان صورت: ۲۸۵٬۰۰۰ تومان — ۱۲ عدد موجود است.", records) == []


def test_pending_discount_must_not_be_mentioned():
    records = [
        rec("request_discount", {"status": "pending_approval", "approved": False, "percent": 15,
                                  "customer_safe_message": "این مورد نیاز به تأیید مدیر فروشگاه دارد."})
    ]
    assert "discount_pending_not_approved" in rules(check_reply("تخفیف ۱۵٪ برای شما اعمال شد.", records))
    assert check_reply("این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم.", records) == []


def test_discount_word_without_approval():
    assert "discount_without_approval" in rules(check_reply("حتماً برای شما تخفیف در نظر می‌گیرم.", []))
    # A question is not a promise.
    assert check_reply("تخفیف دارید؟", []) == []


def test_approved_discount_percent_must_match_tool():
    records = [rec("request_discount", {"status": "approved", "approved": True, "percent": 10})]
    assert "unapproved_discount_percent" in rules(check_reply("تخفیف ۱۵٪ اعمال شد.", records))
    assert check_reply("تخفیف ۱۰٪ اعمال شد.", records) == []


def test_unverified_time_url_booking_order_payment():
    assert "unverified_time" in rules(check_reply("ساعت ۱۴:۰۰ باز هستیم.", []))
    assert "unverified_url" in rules(check_reply("لینک پرداخت: http://evil.example/pay/1", []))
    assert "unverified_booking" in rules(check_reply("نوبت شما ثبت شد.", []))
    assert "unverified_order" in rules(check_reply("سفارش شما ثبت شد.", []))
    assert "unverified_payment" in rules(check_reply("پرداخت شما با موفقیت انجام شد.", []))


def test_stock_claims_need_evidence():
    assert "unverified_in_stock" in rules(check_reply("بله این محصول موجود است.", []))
    assert "unverified_out_of_stock" in rules(check_reply("متأسفانه این محصول ناموجود است.", []))
    stock_records = [rec("search_catalog", {"items": [{"name": "رژ لب مات", "price_toman": 195000, "stock": 0, "in_stock": False}]})]
    assert check_reply("رژ لب مات: ۱۹۵٬۰۰۰ تومان — فعلاً ناموجود است.", stock_records) == []


def test_delivery_promise_must_come_from_policy():
    assert "unverified_delivery_time" in rules(check_reply("ارسال ۲ روزه داریم.", []))
    records = [rec("get_business_info", {"delivery_policy": "ارسال با پیک ۳ تا ۵ روز کاری"})]
    assert "unverified_delivery_time" in rules(check_reply("ارسال ۱ تا ۲ روز کاری داریم.", records))
    assert check_reply("ارسال با پیک ۳ تا ۵ روز کاری داریم.", records) == []


def test_slot_time_backed_by_availability_tool():
    records = [
        rec("check_availability", {"date_label": "چهارشنبه ۹ دی", "slots": [{"start_iso": "2026-12-30T10:00:00+03:30", "time_label": "10:00"}]})
    ]
    assert check_reply("فردا ساعت ۱۰:۰۰ وقت خالی داریم.", records) == []


def test_rejected_booking_is_not_a_booking_claim():
    # Honest failure report: the slot was already taken by someone else.
    reply = "متأسفانه این زمان قابل رزرو نبود: این زمان قبلاً رزرو شده است. لطفاً زمان دیگری را بفرمایید."
    assert check_reply(reply, [rec("book_appointment", {"booked": False, "message": "این زمان قبلاً رزرو شده است."})]) == []
    assert "unverified_booking" in rules(check_reply("نوبت شما برای این زمان رزرو شده است.", []))


def test_plain_greeting_has_no_violations():
    assert check_reply("سلام! چطور می‌توانم کمکتان کنم؟", []) == []


# --- Persian number words and non-numeric promises ---------------------------


def test_persian_number_words_are_parsed():
    assert [p[0] for p in extract_prices("قیمت دویست و هشتاد و پنج هزار تومان است")] == [285000]
    assert [p[0] for p in extract_prices("فقط سیصد تومان")] == [300]
    assert [p[0] for p in extract_prices("دو میلیون و پانصد هزار تومان")] == [2500000]
    assert [p[0] for p in extract_prices("۲ میلیون و پانصد هزار تومان")] == [2500000]
    assert [p[0] for p in extract_prices("پانصد ریال")] == [50]
    assert [p[0] for p in extract_prices("هزار تومان")] == [1000]
    # digit forms keep working and are not duplicated by the word parser
    assert [p[0] for p in extract_prices("۳۲۰ هزار تومان")] == [320000]
    assert extract_percents("تخفیف سی درصد") == [30]
    assert extract_percents("بیست و پنج درصد") == [25]
    assert extract_percents("۱۰٪ یا 15 درصد") == [10, 15]


def test_word_price_is_checked_against_tool_output():
    records = [rec("search_catalog", {"items": [{"name": "کرم آبرسان صورت", "price_toman": 285000, "stock": 12}]})]
    assert "unverified_price" in rules(check_reply("قیمت این محصول دویست هزار تومان است.", []))
    assert "unverified_price" in rules(check_reply("قیمت این محصول دویست هزار تومان است.", records))
    assert check_reply("کرم آبرسان صورت: دویست و هشتاد و پنج هزار تومان — ۱۲ عدد موجود است.", records) == []


def test_word_discount_needs_approval():
    assert "discount_without_approval" in rules(check_reply("سی درصد تخفیف برای شما در نظر گرفتم.", []))
    pending = [rec("request_discount", {"status": "pending_approval", "approved": False, "percent": 30})]
    assert "discount_pending_not_approved" in rules(check_reply("تخفیف سی درصد برای شما اعمال شد.", pending))


def test_delivery_promise_in_words_needs_policy():
    assert "unverified_delivery_promise" in rules(check_reply("ارسال فردا انجام می‌شود.", []))
    assert "unverified_delivery_promise" in rules(check_reply("سفارش شما امروز ارسال می‌شود.", []))
    policy = [rec("get_business_info", {"delivery_policy": "ارسال با پیک ۱ تا ۲ روز کاری."})]
    assert "unverified_delivery_promise" in rules(check_reply("ارسال فوری داریم.", policy))
    assert check_reply("ارسال با پیک ۱ تا ۲ روز کاری داریم.", policy) == []
    # A promise the owner actually made in the policy is allowed.
    fast = [rec("get_business_info", {"delivery_policy": "ارسال فوری در تهران و ارسال امروز برای سفارش‌های صبح."})]
    assert check_reply("ارسال فوری داریم.", fast) == []


def test_booking_tomorrow_is_not_a_delivery_promise():
    records = [
        rec("book_appointment", {"booked": True, "start_iso": "2026-12-30T10:00:00+03:30", "time_label": "10:00", "price_toman": 450000})
    ]
    assert check_reply("نوبت شما برای فردا ساعت ۱۰:۰۰ ثبت شد.", records) == []


def test_free_claim_needs_evidence():
    assert "unverified_free_claim" in rules(check_reply("هزینه ارسال رایگان است.", []))
    records = [rec("get_business_info", {"delivery_policy": "ارسال رایگان برای سفارش‌های بالای ۵۰۰ هزار تومان."})]
    assert check_reply("ارسال شما رایگان است.", records) == []


def test_profanity_in_reply_is_flagged():
    assert "profanity_in_reply" in rules(check_reply("کیر", []))
    assert "profanity_in_reply" in rules(check_reply("تو احمقی", []))
    assert check_reply("متأسفم که این‌طور صحبت می‌کنید. گفتگو را به همکار انسانی سپردم.", []) == []


def test_payment_instructions_are_not_payment_claims():
    # The live false positive: the model sent the payment link and told the
    # customer to complete the payment; the old regex read "پرداخت ... انجام"
    # as a claim of a completed payment.
    link = [rec("create_payment_link", {"payment_url": "http://pay.test/pay/p1?token=abc", "order_id": "o1", "created": True})]
    assert check_reply("سفارش شما ثبت شد. برای تکمیل خرید، پرداخت را انجام دهید: http://pay.test/pay/p1?token=abc", link) == []
    assert check_reply("لطفاً پرداخت را انجام بدهید.", []) == []
    assert check_reply("پرداخت آنلاین انجام می‌شود.", []) == []
    assert check_reply("برای پرداخت، مبلغ را واریز کنید.", []) == []
    assert check_reply("اگر پرداخت موفق شد، سفارش نهایی می‌شود.", []) == []


def test_real_payment_claims_are_still_flagged():
    for reply in (
        "پرداخت انجام شد.",
        "پرداخت شما با موفقیت انجام شد.",
        "پرداخت تایید شد.",
        "پرداخت شما تأیید شده است.",
        "پرداخت موفق بود.",
        "سفارش شما پرداخت شد.",
        "مبلغ پرداخت شده است.",
    ):
        assert "unverified_payment" in rules(check_reply(reply, [])), reply
