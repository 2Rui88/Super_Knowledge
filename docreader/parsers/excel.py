import io
import re
import zipfile
from datetime import date, datetime, time

MAX_CELLS = 1_000_000
MAX_TEXT = 8 << 20


def column_name(number):
    name = ""
    while number:
        number, index = divmod(number - 1, 26)
        name = chr(65 + index) + name
    return name


def display(value, number_format=""):
    if value is None:
        return ""
    if isinstance(value, bool):
        return "TRUE" if value else "FALSE"
    if isinstance(value, datetime):
        return value.date().isoformat() if value.time() == time() else value.isoformat(sep=" ")
    if isinstance(value, (date, time)):
        return value.isoformat()
    if isinstance(value, (int, float)):
        first_format = number_format.split(";")[0]
        percent = re.search(r'(?<![\\"])0(?:\.([0#]+))?\s*%', first_format)
        if percent:
            decimals = len(percent[1] or "")
            return f"{value:.{decimals}%}"
        unit_format = re.fullmatch(r'(0|#,##0)(?:\.(0+))?"([^"]+)"', first_format)
        if unit_format:
            grouping = "," if unit_format[1] == "#,##0" else ""
            decimals = len(unit_format[2] or "")
            return f"{value:{grouping}.{decimals}f}{unit_format[3]}"
        if re.fullmatch(r"0+", first_format) and len(first_format) > 1 and value == int(value):
            return f"{int(value):0{len(first_format)}d}"
        if isinstance(value, float) and value.is_integer():
            return str(int(value))
    return str(value).replace("\x00", "\uFFFD")


def single_line(text):
    return text.replace("\r\n", "\n").replace("\r", "\n").replace("\n", r"\n")


class ExcelParser:
    def parse(self, payload, extension, header_row):
        if header_row < 1:
            raise ValueError("header row must be positive")
        records, cell_count, text_count = [], 0, 0
        sheets = self.xlsx(payload) if extension == ".xlsx" else self.xls(payload)
        for sheet, rows in sheets:
            headers, used = [], set()
            for row, values in enumerate(rows, 1):
                cell_count += max(1, len(values))
                if cell_count > MAX_CELLS:
                    raise ValueError("workbook exceeds the cell limit")
                if row < header_row:
                    continue
                if row == header_row:
                    headers = [single_line(value.strip()) for value in values]
                    continue
                for index in range(len(used), len(values)):
                    column = column_name(index + 1)
                    base = headers[index] if index < len(headers) and headers[index] else column
                    name, suffix = base, 2
                    while name in used:
                        name = f"{base} ({suffix})"
                        suffix += 1
                    used.add(name)
                    if index < len(headers):
                        headers[index] = name
                    else:
                        headers.append(name)
                fields = [
                    {"column": index + 1, "name": headers[index], "value": single_line(value)}
                    for index, value in enumerate(values)
                    if value.strip()
                ]
                if not fields:
                    continue
                text = ", ".join(f"{field['name']}: {field['value']}" for field in fields)
                text_count += len(text) + len(sheet)
                if text_count > MAX_TEXT:
                    raise ValueError("workbook exceeds the extracted text limit")
                records.append({"sheet": sheet, "row": row, "text": text, "fields": fields})
        return records

    def xlsx(self, payload):
        import openpyxl

        with zipfile.ZipFile(io.BytesIO(payload)) as archive:
            if len(archive.infolist()) > 10_000 or sum(entry.file_size for entry in archive.infolist()) > 64 << 20:
                raise ValueError("expanded workbook exceeds the size limit")
        workbook = openpyxl.load_workbook(io.BytesIO(payload), read_only=True, data_only=True, keep_links=False)
        try:
            for sheet in workbook.worksheets:
                # Some generated workbooks underreport their used range.
                sheet.reset_dimensions()
                yield sheet.title, (
                    [display(cell.value, getattr(cell, "number_format", "") or "") for cell in row]
                    for row in sheet.iter_rows()
                )
        finally:
            workbook.close()

    def xls(self, payload):
        import xlrd

        workbook = xlrd.open_workbook(file_contents=payload, formatting_info=True, on_demand=True, ragged_rows=True)
        try:
            def row_values(sheet, index):
                values = []
                for cell in sheet.row(index):
                    value = cell.value
                    if cell.ctype == xlrd.XL_CELL_DATE:
                        parts = xlrd.xldate_as_tuple(value, workbook.datemode)
                        value = time(*parts[3:]) if parts[:3] == (0, 0, 0) else datetime(*parts)
                    elif cell.ctype == xlrd.XL_CELL_BOOLEAN:
                        value = bool(value)
                    elif cell.ctype == xlrd.XL_CELL_ERROR:
                        value = xlrd.error_text_from_code.get(value, "#ERROR")
                    number_format = ""
                    if cell.xf_index is not None:
                        number_format = workbook.format_map[workbook.xf_list[cell.xf_index].format_key].format_str
                    values.append(display(value, number_format))
                return values

            for index, name in enumerate(workbook.sheet_names()):
                sheet = workbook.sheet_by_index(index)
                yield name, (row_values(sheet, row) for row in range(sheet.nrows))
                workbook.unload_sheet(index)
        finally:
            workbook.release_resources()
